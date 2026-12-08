package acceptance

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A program named without a directory is looked up in the PATH that the
// command runs with. A request that sets PATH in env reaches a program in
// that PATH, and no longer one that is only in the agent's.
func TestProgramIsLookedUpInThePathOfTheRequest(t *testing.T) {
	covers(t, "PROC-1", "PROC-2", "ADR 0027")
	t.Parallel()
	agent := startAgent(t)
	// The helper program is in a directory of its own, which is not in the
	// agent's PATH. Its name is given without that directory.
	helperDir, helperName := filepath.Split(helperBinary)
	helperDir = filepath.Clean(helperDir)
	byName := append([]string{helperName}, steps("exit:7")[1:]...)
	elsewhere := t.TempDir()

	t.Run("found in the PATH of the request", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{Argv: byName, Env: map[string]string{"PATH": helperDir}})
		finished := waitFinished(t, agent, started.ID)
		if finished.Outcome != client.OutcomeExited || finished.ExitCode == nil || *finished.ExitCode != 7 {
			t.Errorf("outcome %q with detail %q, want the helper program to run and exit with 7", finished.Outcome, finished.Detail)
		}
	})
	t.Run("found in a later entry of that PATH", func(t *testing.T) {
		path := strings.Join([]string{elsewhere, helperDir}, string(filepath.ListSeparator))
		started := startProcess(t, agent, client.StartRequest{Argv: byName, Env: map[string]string{"PATH": path}})
		finished := waitFinished(t, agent, started.ID)
		if finished.Outcome != client.OutcomeExited || finished.ExitCode == nil || *finished.ExitCode != 7 {
			t.Errorf("outcome %q with detail %q, want the helper program to run and exit with 7", finished.Outcome, finished.Detail)
		}
	})
	t.Run("not found without it", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{Argv: byName})
		finished := waitFinished(t, agent, started.ID)
		if finished.Outcome != client.OutcomeStartFailed || finished.Detail == "" {
			t.Errorf("outcome %q with detail %q, want start_failed and a reason", finished.Outcome, finished.Detail)
		}
	})
	// The suite itself was started by the go command, so the agent, which
	// has the suite's environment, finds "go" in its own PATH.
	t.Run("the agent's PATH is not searched as well", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{Argv: []string{"go", "version"}, Env: map[string]string{"PATH": elsewhere}})
		finished := waitFinished(t, agent, started.ID)
		if finished.Outcome != client.OutcomeStartFailed || finished.Detail == "" {
			t.Errorf("outcome %q with detail %q, want start_failed and a reason", finished.Outcome, finished.Detail)
		}
	})
	t.Run("the agent's PATH is searched when the request sets none", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{Argv: []string{"go", "version"}, Env: map[string]string{"OTHER": "value"}})
		finished := waitFinished(t, agent, started.ID)
		if finished.Outcome != client.OutcomeExited || finished.ExitCode == nil || *finished.ExitCode != 0 {
			t.Errorf("outcome %q with detail %q, want the go command to run", finished.Outcome, finished.Detail)
		}
	})
}
