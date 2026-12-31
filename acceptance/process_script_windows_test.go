package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// cmd.exe can run the script in the Windows directory and still exit zero.
// Check for execution independently of the recorded request and outcome.
func TestWindowsScriptWorkingDirectory(t *testing.T) {
	covers(t, "PROC-10", "ADR 0017", "ADR 0027")
	local := t.TempDir()
	if len(filepath.VolumeName(local)) != 2 {
		t.Skip("requires a temporary directory on a drive letter")
	}
	a := startAgent(t)
	t.Run("extended drive", func(t *testing.T) {
		requireScriptDirectoryFailure(t, a, "extended", `\\?\`+local)
	})
	unc := `\\localhost\` + local[:1] + "$" + local[2:]
	t.Run("explicit UNC", func(t *testing.T) {
		requireScriptDirectoryFailure(t, a, "explicit", unc)
	})
	t.Run("accessible UNC", func(t *testing.T) {
		if _, err := os.Stat(unc); err != nil {
			t.Skipf("loopback share unavailable: %v", err)
		}
		inherited := startBinaryIn(t, unc, agentBinary, nil, nil)
		info, err := inherited.Client.Agent(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.EqualFold(info.Cwd, unc) {
			t.Fatalf("agent cwd = %q, want %q", info.Cwd, unc)
		}
		marker := requireScriptDirectoryFailure(t, inherited, "inherited", "")
		override := startProcess(t, inherited, client.StartRequest{ExpectedInstanceID: inherited.InstanceID, Cwd: local, Script: directoryScript(marker)})
		requireExited(t, waitFinished(t, inherited, override.ID), 3)
		data, err := os.ReadFile(marker)
		if err != nil || !strings.EqualFold(strings.TrimSpace(string(data)), local) {
			t.Fatalf("override recorded %q (%v), want %q", data, err, local)
		}

		direct := startProcess(t, a, client.StartRequest{ExpectedInstanceID: a.InstanceID, Cwd: unc, Argv: []string{helperBinary, "dump"}})
		requireExited(t, waitFinished(t, a, direct.ID), 0)
		var report struct{ Cwd string }
		stdout := readOutput(t, a, direct.ID, client.Stdout, client.OutputOptions{})
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatal(err)
		}
		if !strings.EqualFold(report.Cwd, unc) {
			t.Errorf("program cwd = %q, want %q", report.Cwd, unc)
		}
	})
}

func directoryScript(marker string) string {
	return "@cd > \"" + marker + "\"\n@exit /b 3\n"
}

func requireScriptDirectoryFailure(t *testing.T, a *Agent, id, cwd string) string {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	req := client.StartRequest{ExpectedInstanceID: a.InstanceID, RequestID: id, Cwd: cwd, Script: directoryScript(marker)}
	p := waitFinished(t, a, startProcess(t, a, req).ID)
	if p.Outcome != client.OutcomeStartFailed || !strings.Contains(p.Detail, "drive-letter") || p.ExitCode != nil || p.StartedAt != nil || p.PID != 0 || p.Cwd != cwd {
		t.Errorf("outcome=%q detail=%q exit=%v started=%v pid=%d cwd=%q, want drive-letter start failure for %q", p.Outcome, p.Detail, p.ExitCode, p.StartedAt, p.PID, p.Cwd, cwd)
	}
	requireRepeat(t, a, req, p.ID)
	requireRetainedConflict(t, a, id)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("script marker stat = %v, want absent", err)
	}
	return marker
}
