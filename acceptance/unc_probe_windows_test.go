//go:build windows && !acceptance_bundle

package acceptance

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/windows"
)

func TestUNCObservation(t *testing.T) {
	covers(t, "PROC-1", "PROC-3", "ADR 0017")
	dir := t.TempDir()
	unc := "\\\\localhost\\" + dir[:1] + "$" + dir[2:]
	const marker = "unc-probe-marker.txt"
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("probe"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(path string) bool {
		b, err := os.ReadFile(filepath.Join(path, marker))
		return err == nil && string(b) == "probe"
	}
	if !check(dir) || !check(unc) {
		t.Fatalf("preflight failed %q %q", dir, unc)
	}
	t.Log("marker readable via local and UNC")
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	script := "@echo off\r\ncd\r\nif exist " + marker + " (echo marker-present) else (echo marker-absent)\r\nexit /b 0\r\n"
	batch := filepath.Join(t.TempDir(), "probe.bat")
	if err := os.WriteFile(batch, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	a := startAgent(t)
	root, _ := windows.UTF16PtrFromString(dir[:3])
	var v [128]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &v[0], 128); err != nil {
		t.Fatal(err)
	}
	for label, cwd := range map[string]string{
		"drive": dir, "extended": `\\?\` + dir, "device": `\\.\` + dir,
		"volume": windows.UTF16ToString(v[:]) + dir[3:],
		"unc":    unc, "extendedUNC": `\\?\UNC\` + unc[2:], "deviceUNC": `\\.\UNC\` + unc[2:], "forward": filepath.ToSlash(unc),
	} {
		t.Logf("case=%s accessible=%t", label, check(cwd))
		for _, kind := range []string{"native", "batch"} {
			for _, via := range []string{"standalone", "agent"} {
				t.Run(via+"-"+kind+"-"+label, func(t *testing.T) {
					var stdout, stderr string
					if via == "standalone" {
						cmd := exec.Command(helperBinary, "dump")
						if kind == "batch" {
							cmd = exec.Command(filepath.Join(sys, "cmd.exe"))
							cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd.exe /d /s /c \"\"" + batch + "\"\""}
						}
						cmd.Dir = cwd
						var out, diag bytes.Buffer
						cmd.Stdout = &out
						cmd.Stderr = &diag
						err := cmd.Run()
						stdout, stderr = out.String(), diag.String()
						t.Logf("request=%q result=%v stderr=%q", cwd, err, stderr)
						if err != nil {
							t.Logf("stdout=%q", stdout)
							return
						}
					} else {
						req := client.StartRequest{ExpectedInstanceID: a.InstanceID, Cwd: cwd}
						if kind == "batch" {
							req.Script = script
						} else {
							req.Argv = []string{helperBinary, "dump"}
						}
						started := startProcess(t, a, req)
						done := waitFinished(t, a, started.ID)
						stdout = readOutput(t, a, done.ID, client.Stdout, client.OutputOptions{})
						stderr = readOutput(t, a, done.ID, client.Stderr, client.OutputOptions{})
						t.Logf("request=%q record=%q stderr=%q", cwd, done.Cwd, stderr)
						if done.Outcome != "exited" {
							t.Logf("outcome=%s detail=%s", done.Outcome, done.Detail)
							return
						}
						requireExited(t, done, 0)
					}
					var actual string
					if kind == "native" {
						var report struct{ Cwd string }
						if err := json.Unmarshal([]byte(stdout), &report); err != nil {
							t.Fatal(err)
						}
						actual = report.Cwd
					} else {
						actual, _, _ = strings.Cut(strings.TrimSpace(stdout), "\r\n")
						t.Logf("script=%q", stdout)
					}
					if !filepath.IsAbs(actual) {
						t.Fatalf("invalid actual directory %q", actual)
					}
					t.Logf("observed=%q marker=%t exit=0", actual, check(actual))
					if cwd == dir && !check(actual) {
						t.Error("control missed marker")
					}
				})
			}
		}
	}
}
