//go:build !acceptance_bundle

package acceptance

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type delivery struct {
	revision string
	sums     map[string]string
	archive  bytes.Buffer
}

func (d *delivery) verifyFiles() string {
	script := "sha256sum -c --status - <<'SUMS'\n"
	for _, name := range []string{"remote-agent", "testprog", "agent.json", "agent.crt", "agent.key", "client-ca.crt"} {
		script += fmt.Sprintf("%s  %s\n", d.sums[name], name)
	}
	return script + "SUMS\n"
}

func cleanCheckout(ctx context.Context) (string, error) {
	status, err := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		return "", err
	}
	if len(status) != 0 {
		return "", errors.New("guest case requires a clean checkout")
	}
	head, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(head)), err
}

func checkProgram(info *buildinfo.BuildInfo, pkg, revision string) error {
	if info.Path != pkg {
		return fmt.Errorf("expected package %s, got %s", pkg, info.Path)
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	for key, want := range map[string]string{"GOOS": "linux", "GOARCH": "arm64", "CGO_ENABLED": "0", "vcs": "git", "vcs.revision": revision, "vcs.modified": "false"} {
		if settings[key] != want {
			return fmt.Errorf("%s: expected %s=%s, got %q", pkg, key, want, settings[key])
		}
	}
	return nil
}

func bundleFile(root, name string) ([]byte, error) {
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	// Reject pipes and large sparse files before they can exhaust setup.
	if !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return nil, fmt.Errorf("invalid bundle file %s", name)
	}
	return os.ReadFile(path)
}

func prepareDelivery(ctx context.Context, dir string, s *tlsSetup) (*delivery, error) {
	rev, err := cleanCheckout(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkManifest(dir, rev); err != nil {
		return nil, err
	}
	d := &delivery{revision: rev, sums: map[string]string{}}
	tw := tar.NewWriter(&d.archive)
	files := map[string][]byte{
		"agent.crt": s.agent.PEM, "agent.key": s.agent.KeyPEM, "client-ca.crt": s.clientCA.PEM,
		"agent.json": []byte(`{"listen":"127.0.0.1:0","state_dir":"state","tls":{"certificate":"agent.crt","private_key":"agent.key","client_ca":"client-ca.crt"}}`),
	}
	for name, pkg := range map[string]string{"remote-agent": agentPackage, "testprog": helperPackage} {
		data, err := bundleFile(dir, name)
		if err != nil {
			return nil, err
		}
		info, err := buildinfo.Read(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if err := checkProgram(info, pkg, rev); err != nil {
			return nil, err
		}
		d.sums[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		if err := writeDelivery(tw, name, data, 0700); err != nil {
			return nil, err
		}
	}
	for name, data := range files {
		d.sums[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := writeDelivery(tw, name, data, 0600); err != nil {
			return nil, err
		}
	}
	return d, tw.Close()
}

func writeDelivery(tw *tar.Writer, name string, data []byte, mode int64) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data))}); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	return nil
}

func checkManifest(dir, rev string) error {
	contract, err := os.ReadFile(filepath.Join(contractRoot, "api", "openapi.yaml"))
	if err != nil {
		return err
	}
	for name, want := range map[string][]byte{"revision.txt": []byte(rev + "\n"), "api/openapi.yaml": contract} {
		data, err := bundleFile(dir, name)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, want) {
			return fmt.Errorf("bundle %s differs from checkout", name)
		}
	}
	return nil
}
