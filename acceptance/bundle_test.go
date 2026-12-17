//go:build acceptance_bundle

package acceptance

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// bundleRevision is set by the builder so a mismatched revision file
// cannot silently label the run with the wrong commit.
var bundleRevision string

func TestMain(m *testing.M) {
	flag.Parse()
	if err := loadBundle(); err != nil {
		fmt.Fprintln(os.Stderr, "acceptance:", err)
		os.Exit(1)
	}
	fmt.Println("acceptance revision", bundleRevision)
	os.Exit(m.Run())
}

func loadBundle() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	contractRoot = filepath.Dir(executable)
	setPrograms(contractRoot)
	revision, err := os.ReadFile(filepath.Join(contractRoot, "revision.txt"))
	if err != nil {
		return err
	}
	if bundleRevision == "" || strings.TrimSpace(string(revision)) != bundleRevision {
		return fmt.Errorf("revision.txt does not match suite revision %q", bundleRevision)
	}
	for _, path := range []string{agentBinary, helperBinary} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 || runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
			return fmt.Errorf("%s is not an executable file", path)
		}
	}
	if runtime.GOOS == "linux" {
		path := filepath.Join(contractRoot, servicePath)
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%s is not a nonempty unit file", path)
		}
	}
	if _, err := loadAPIDocument(); err != nil {
		return err
	}
	ids, err := requirements()
	if err != nil {
		return err
	}
	if !ids["QA-1"] {
		return fmt.Errorf("docs/design.md does not define QA-1")
	}
	if !hasDecisionRecord("0022") {
		return fmt.Errorf("docs/adr must contain ADR 0022")
	}
	return nil
}
