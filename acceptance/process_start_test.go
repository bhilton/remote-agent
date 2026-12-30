package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A command given as an argument list is run directly: every argument
// reaches the program exactly as it was sent, whatever a shell would make of
// it, in the working directory and with the environment that were asked for.
func TestArgumentListReachesTheProgramUnchanged(t *testing.T) {
	covers(t, "PROC-1", "PROC-2", "PROC-3", "ADR 0017", "ADR 0027")
	t.Parallel()
	agent := startAgent(t)
	cwd := t.TempDir()
	arguments := []string{
		"plain", "two words", "", `quote"inside`, `back\slash\`, `a&b|c<d>e^f`,
		"%PATH% $PATH", "ünï-日本", "trailing space ", "'single'", "*",
	}
	before := time.Now().Add(-time.Second)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               append([]string{helperBinary, "dump"}, arguments...),
		Cwd:                cwd,
		Env:                map[string]string{"TESTPROG_GREETING": "hello world"},
		Labels:             map[string]string{"case": "arguments"},
	})
	if started.ID == "" || started.AcceptedAt.Before(before) {
		t.Errorf("the answer to the start has id %q and accepted_at %s", started.ID, started.AcceptedAt)
	}

	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 0)
	if finished.StartedAt == nil || finished.FinishedAt == nil || finished.PID == 0 {
		t.Errorf("started_at %v, finished_at %v, pid %d; want all three set", finished.StartedAt, finished.FinishedAt, finished.PID)
	}
	if finished.Labels["case"] != "arguments" || finished.Cwd != cwd {
		t.Errorf("labels %v and cwd %q are not what was sent", finished.Labels, finished.Cwd)
	}

	var report struct {
		Args          []string          `json:"args"`
		Cwd           string            `json:"cwd"`
		PWD           string            `json:"pwd"`
		Env           map[string]string `json:"env"`
		InheritedPath bool              `json:"inherited_path"`
	}
	stdout := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{})
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("the program printed %q: %v", stdout, err)
	}
	if !reflect.DeepEqual(report.Args, arguments) {
		t.Errorf("the program received %q, want %q", report.Args, arguments)
	}
	if !sameFile(t, report.Cwd, cwd) {
		t.Errorf("the program ran in %s, want %s", report.Cwd, cwd)
	}
	// Getwd can return the correct directory even when PWD is stale.
	if runtime.GOOS != "windows" && report.PWD != filepath.Clean(cwd) {
		t.Errorf("the program received PWD %q, want %q", report.PWD, filepath.Clean(cwd))
	}
	if report.Env["TESTPROG_GREETING"] != "hello world" {
		t.Errorf("the program saw the environment %v", report.Env)
	}
	if !report.InheritedPath {
		t.Error("the program did not inherit the agent's environment")
	}
}

// sameFile compares two paths by what they name, because a temporary
// directory can be reached through a symbolic link.
func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	first, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(first, second)
}

// The exit code of the command is recorded, and so are its stdout and its
// stderr, each in a file of its own.
func TestExitCodeAndOutputAreRecorded(t *testing.T) {
	covers(t, "PROC-2", "PROC-3", "ADR 0005")
	t.Parallel()
	agent := startAgent(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("out:to stdout", "err:to stderr", "exit:7")})

	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 7)
	if got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{}); got != "to stdout" {
		t.Errorf("stdout = %q, want %q", got, "to stdout")
	}
	if got := readOutput(t, agent, started.ID, client.Stderr, client.OutputOptions{}); got != "to stderr" {
		t.Errorf("stderr = %q, want %q", got, "to stderr")
	}
	if finished.Stdout == nil || finished.Stdout.Size != 9 || finished.Stderr == nil || finished.Stderr.Size != 9 {
		t.Errorf("the record reports stdout %+v and stderr %+v, want 9 bytes each", finished.Stdout, finished.Stderr)
	}

	// The process wrote the files itself, in the state location, where they
	// stay as evidence.
	dir := filepath.Join(agent.StateDir, "processes", started.ID)
	for name, want := range map[string]string{"stdout.log": "to stdout", "stderr.log": "to stderr"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
			t.Errorf("%s holds %q (%v), want %q", name, data, err, want)
		}
	}
	for _, name := range []string{"request.json", "runner.ndjson"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("the process directory has no %s: %v", name, err)
		}
	}
}

// A command that cannot be started is tracked like any other: the process
// finishes, and its outcome says that the start failed and why.
func TestCommandThatCannotBeStarted(t *testing.T) {
	covers(t, "PROC-2")
	t.Parallel()
	agent := startAgent(t)
	missing := filepath.Join(t.TempDir(), "no-such-program")
	requests := map[string]client.StartRequest{
		"program that does not exist":   {ExpectedInstanceID: agent.InstanceID, Argv: []string{missing}},
		"directory that does not exist": {ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0"), Cwd: missing},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			started := startProcess(t, agent, request)
			finished := waitFinished(t, agent, started.ID)
			if finished.Outcome != client.OutcomeStartFailed || finished.Detail == "" {
				t.Errorf("outcome %q with detail %q, want start_failed and a reason", finished.Outcome, finished.Detail)
			}
			if finished.ExitCode != nil || finished.StartedAt != nil || finished.FinishedAt == nil {
				t.Errorf("exit code %v, started_at %v, finished_at %v; want only finished_at", finished.ExitCode, finished.StartedAt, finished.FinishedAt)
			}
		})
	}
}

// Recording is chosen per process and per stream: a stream can be thrown
// away, and stderr can go into the file of stdout, where the two stay in
// the order they were written.
func TestCaptureIsChosenPerProcess(t *testing.T) {
	covers(t, "PROC-3", "ADR 0005")
	t.Parallel()
	agent := startAgent(t)

	t.Run("stderr into stdout", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{
			ExpectedInstanceID: agent.InstanceID,
			Argv:               steps("out:1", "err:2", "out:3", "err:4"),
			Capture:            &client.Capture{Stderr: client.CaptureStdout},
		})
		finished := waitFinished(t, agent, started.ID)
		requireExited(t, finished, 0)
		if got := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{}); got != "1234" {
			t.Errorf("stdout = %q, want both streams in order, 1234", got)
		}
		if finished.Stderr != nil {
			t.Errorf("the record reports stderr %+v, want none", finished.Stderr)
		}
		_, err := agent.Client.ProcessOutput(context.Background(), started.ID, client.Stderr, client.OutputOptions{})
		requireErrorCode(t, err, http.StatusNotFound, "output_not_captured")
	})

	t.Run("discarded", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{
			ExpectedInstanceID: agent.InstanceID,
			Argv:               steps("out:lost", "err:lost", "exit:2"),
			Capture:            &client.Capture{Stdout: client.CaptureDiscard, Stderr: client.CaptureDiscard},
		})
		finished := waitFinished(t, agent, started.ID)
		requireExited(t, finished, 2)
		if finished.Stdout != nil || finished.Stderr != nil {
			t.Errorf("the record reports stdout %+v and stderr %+v, want none", finished.Stdout, finished.Stderr)
		}
		for _, stream := range []client.Stream{client.Stdout, client.Stderr} {
			_, err := agent.Client.ProcessOutput(context.Background(), started.ID, stream, client.OutputOptions{})
			requireErrorCode(t, err, http.StatusNotFound, "output_not_captured")
		}
		dir := filepath.Join(agent.StateDir, "processes", started.ID)
		for _, name := range []string{"stdout.log", "stderr.log"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				t.Errorf("%s exists although the stream is discarded", name)
			}
		}
	})
}
