// Command bundle builds a standalone acceptance suite from a clean checkout
// for a guest without Go (ADR 0022). Run it from the repository root.
package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	target := flag.String("target", "", "guest GOOS/GOARCH")
	output := flag.String("o", "", "new tar.gz file outside the checkout")
	flag.Parse()
	if *target == "" || *output == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := buildBundle(*target, *output); err != nil {
		fmt.Fprintln(os.Stderr, "bundle:", err)
		os.Exit(1)
	}
}

func cleanRevision() (string, error) {
	status, err := exec.Command("git", "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	if len(status) != 0 {
		return "", fmt.Errorf("checkout is not clean:\n%s", status)
	}
	head, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	return strings.TrimSpace(string(head)), nil
}

func buildBundle(target, output string) error {
	ext := ""
	switch target {
	case "windows/amd64":
		ext = ".exe"
	case "linux/amd64", "linux/arm64", "darwin/arm64":
	default:
		return fmt.Errorf("unsupported target %q", target)
	}
	revision, err := cleanRevision()
	if err != nil {
		return err
	}
	// Name the source checks explicitly so the native TestMain never builds
	// programs for the host during a cross-build.
	checks := exec.Command("go", "test", "-v", "-count=1", "imports_test.go", "dependencies_test.go", "covers_test.go")
	checks.Dir = "acceptance"
	// An inherited -run or -skip can make mandatory checks pass without
	// running. A nonempty GOFLAGS also overrides saved go env settings.
	env := append(os.Environ(), "GOFLAGS=-mod=readonly")
	checks.Env = env
	checks.Stdout, checks.Stderr = os.Stdout, os.Stderr
	if err := checks.Run(); err != nil {
		return fmt.Errorf("source checks: %w", err)
	}

	dir, err := os.MkdirTemp("", "acceptance-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	goos, arch, _ := strings.Cut(target, "/")
	var programs []string
	for _, program := range []struct {
		name, pkg string
		args      []string
	}{
		{"remote-agent", "./cmd/remote-agent", []string{"build"}},
		{"testprog", "./acceptance/testprog", []string{"build"}},
		{"acceptance.test", "./acceptance", []string{"test", "-c", "-tags=acceptance_bundle", "-ldflags=-X github.com/bhilton/remote-agent/acceptance.bundleRevision=" + revision}},
	} {
		name := program.name + ext
		cmd := exec.Command("go", append(program.args, "-o", filepath.Join(dir, name), program.pkg)...)
		cmd.Env = append(env, "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+arch)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("building %s: %w", name, err)
		}
		programs = append(programs, name)
	}
	if err := os.WriteFile(filepath.Join(dir, "revision.txt"), []byte(revision+"\n"), 0644); err != nil {
		return err
	}
	return writeArchive(output, dir, programs, revision, goos)
}

func writeArchive(output, dir string, programs []string, revision, goos string) error {
	file, err := os.CreateTemp(filepath.Dir(output), ".acceptance-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	if err := errors.Join(addFiles(tw, dir, programs, goos), tw.Close(), gz.Close(), file.Close()); err != nil {
		return err
	}
	after, err := cleanRevision()
	if err != nil {
		return err
	}
	if after != revision {
		return fmt.Errorf("HEAD changed from %s to %s", revision, after)
	}
	// A hard link publishes the complete archive without replacing a file
	// that appeared at the destination during the build.
	return os.Link(file.Name(), output)
}

func addFiles(tw *tar.Writer, dir string, programs []string, goos string) error {
	for _, name := range programs {
		if err := addFile(tw, dir, name, 0755); err != nil {
			return err
		}
	}
	if err := addFile(tw, dir, "revision.txt", 0644); err != nil {
		return err
	}
	records, err := filepath.Glob("docs/adr/*.md")
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return errors.New("no records in docs/adr")
	}
	if goos == "linux" {
		records = append(records, "deploy/systemd/remote-agent.service")
	}
	for _, path := range append(records, "api/openapi.yaml", "docs/design.md") {
		if err := addFile(tw, ".", path, 0644); err != nil {
			return err
		}
	}
	return nil
}

func addFile(tw *tar.Writer, dir, name string, mode int64) error {
	file, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(name), Size: info.Size(), Mode: mode}); err != nil {
		return err
	}
	_, err = io.Copy(tw, file)
	return err
}
