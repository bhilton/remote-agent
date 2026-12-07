package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// The runner needs a real command to run. The test binary plays it: started
// with commandVar set, TestMain carries out the steps in it instead of
// running the tests. That behaves the same on every operating system, which
// a shell command would not.
const commandVar = "RUNNER_TEST_COMMAND"

func TestMain(m *testing.M) {
	if steps := os.Getenv(commandVar); steps != "" {
		os.Exit(commandStandIn(steps))
	}
	os.Exit(m.Run())
}

// commandStandIn carries out steps separated by ";": "out:TEXT" and
// "err:TEXT" print, "args" prints the arguments as JSON, "env:NAME" prints a
// variable, "cwd" prints the working directory, "die" ends the process the
// way a crash does, and "exit:N" ends it with a code.
func commandStandIn(steps string) int {
	for _, step := range strings.Split(steps, ";") {
		name, value, _ := strings.Cut(step, ":")
		switch name {
		case "out":
			fmt.Fprint(os.Stdout, value)
		case "err":
			fmt.Fprint(os.Stderr, value)
		case "args":
			_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		case "env":
			fmt.Fprint(os.Stdout, os.Getenv(value))
		case "cwd":
			dir, _ := os.Getwd()
			fmt.Fprint(os.Stdout, dir)
		case "die":
			dieAbnormally()
		case "exit":
			code, _ := strconv.Atoi(value)
			return code
		}
	}
	return 0
}

// standIn returns a request that runs the stand-in with the given steps.
func standIn(steps string, arguments ...string) process.Request {
	return process.Request{
		Argv: append([]string{os.Args[0]}, arguments...),
		Env:  map[string]string{commandVar: steps},
	}
}

// ran records the request, runs the runner on it in this process and
// returns what the records say afterwards.
func ran(t *testing.T, request process.Request) (*process.Process, process.Dir) {
	t.Helper()
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	store := process.NewStore(filepath.Join(t.TempDir(), "processes"))
	dir, err := store.Create("01ARYZ6S410000000000000000", &request, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if err := Run(dir, &log); err != nil {
		t.Fatalf("Run: %v (the runner's log: %q)", err, log.String())
	}
	p, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	return p, dir
}

func requireExited(t *testing.T, p *process.Process, code int64) {
	t.Helper()
	if p.Outcome != process.OutcomeExited || p.ExitCode == nil || *p.ExitCode != code {
		t.Fatalf("outcome %q with exit code %v (%s), want exited with %d", p.Outcome, describe(p.ExitCode), p.Detail, code)
	}
}

func describe(code *int64) string {
	if code == nil {
		return "none"
	}
	return strconv.FormatInt(*code, 10)
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunRecordsExitCodeAndOutput(t *testing.T) {
	before := time.Now().UTC().Truncate(time.Millisecond)
	p, dir := ran(t, standIn("out:to stdout;err:to stderr;exit:3"))
	requireExited(t, p, 3)
	if p.PID == 0 || p.PID == os.Getpid() {
		t.Errorf("the recorded process ID is %d, want that of the command", p.PID)
	}
	if p.StartedAt.Before(before) || p.FinishedAt.Before(p.StartedAt) {
		t.Errorf("started at %s and finished at %s, after %s", p.StartedAt, p.FinishedAt, before)
	}
	if got := content(t, dir.StdoutFile()); got != "to stdout" {
		t.Errorf("stdout.log holds %q", got)
	}
	if got := content(t, dir.StderrFile()); got != "to stderr" {
		t.Errorf("stderr.log holds %q", got)
	}
}

// An argument list reaches the program as it was given: no shell reads it,
// so nothing in it is special (ADR 0017).
func TestRunPassesArgumentsUnchanged(t *testing.T) {
	arguments := []string{"plain", "", "two words", `quote"inside`, `back\slash\`, "%PATH%", "$HOME", "a&b|c>d", "ünï-日本", "*"}
	p, dir := ran(t, standIn("args", arguments...))
	requireExited(t, p, 0)
	var got []string
	if err := json.Unmarshal([]byte(content(t, dir.StdoutFile())), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, arguments) {
		t.Errorf("the program received %q, want %q", got, arguments)
	}
}

func TestRunCapture(t *testing.T) {
	t.Run("both streams in one file, in order", func(t *testing.T) {
		request := standIn("out:one;err:two;out:three")
		request.Capture = process.Capture{Stdout: process.CaptureFile, Stderr: process.CaptureStdout}
		p, dir := ran(t, request)
		requireExited(t, p, 0)
		if got := content(t, dir.StdoutFile()); got != "onetwothree" {
			t.Errorf("stdout.log holds %q, want onetwothree", got)
		}
		requireNoFile(t, dir.StderrFile())
	})
	t.Run("discarded streams leave no file", func(t *testing.T) {
		request := standIn("out:one;err:two;exit:1")
		request.Capture = process.Capture{Stdout: process.CaptureDiscard, Stderr: process.CaptureDiscard}
		p, dir := ran(t, request)
		requireExited(t, p, 1)
		requireNoFile(t, dir.StdoutFile())
		requireNoFile(t, dir.StderrFile())
	})
	t.Run("stderr to a discarded stdout is discarded", func(t *testing.T) {
		request := standIn("out:one;err:two")
		request.Capture = process.Capture{Stdout: process.CaptureDiscard, Stderr: process.CaptureStdout}
		p, dir := ran(t, request)
		requireExited(t, p, 0)
		requireNoFile(t, dir.StdoutFile())
		requireNoFile(t, dir.StderrFile())
	})
}

func requireNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists (%v), want no such file", filepath.Base(path), err)
	}
}

// The request's variables are added to the environment the runner has: one
// of the same name is replaced and the others stay.
func TestRunEnvironment(t *testing.T) {
	t.Setenv("RUNNER_TEST_KEPT", "kept")
	t.Setenv("RUNNER_TEST_REPLACED", "old")
	request := standIn("env:RUNNER_TEST_KEPT;out:,;env:RUNNER_TEST_REPLACED;out:,;env:RUNNER_TEST_NEW")
	request.Env["RUNNER_TEST_REPLACED"] = "new"
	request.Env["RUNNER_TEST_NEW"] = "added = here"
	p, dir := ran(t, request)
	requireExited(t, p, 0)
	if got := content(t, dir.StdoutFile()); got != "kept,new,added = here" {
		t.Errorf("the command saw %q, want kept,new,added = here", got)
	}
}

func TestRunWorkingDirectory(t *testing.T) {
	// The directory is resolved, because the temporary directory can be
	// reached through a link and the command reports where it really is.
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	request := standIn("cwd")
	request.Cwd = cwd
	p, dir := ran(t, request)
	requireExited(t, p, 0)
	got, err := filepath.EvalSymlinks(content(t, dir.StdoutFile()))
	if err != nil {
		t.Fatal(err)
	}
	if got != cwd {
		t.Errorf("the command ran in %s, want %s", got, cwd)
	}
}

// A command that cannot be started is an outcome of the process. The runner
// records it and has done its job.
func TestRunRecordsACommandThatCannotBeStarted(t *testing.T) {
	cases := map[string]process.Request{
		"no such program":   {Argv: []string{filepath.Join(t.TempDir(), "no-such-program")}},
		"no such directory": {Argv: []string{os.Args[0]}, Cwd: filepath.Join(t.TempDir(), "no-such-directory")},
	}
	for name, request := range cases {
		t.Run(name, func(t *testing.T) {
			p, _ := ran(t, request)
			if p.Outcome != process.OutcomeStartFailed || p.Detail == "" || p.ExitCode != nil {
				t.Errorf("outcome %q, detail %q, exit code %s; want start_failed with a detail", p.Outcome, p.Detail, describe(p.ExitCode))
			}
			if p.PID != 0 || !p.StartedAt.IsZero() {
				t.Errorf("a command that never started has process ID %d and start time %s", p.PID, p.StartedAt)
			}
		})
	}
}

// A script goes through the platform's shell by way of its file, and the
// exit code is the shell's (ADR 0017).
func TestRunScript(t *testing.T) {
	script := "echo from the script\nexit 4\n"
	if runtime.GOOS == "windows" {
		script = "@echo off\necho from the script\nexit /b 4\n"
	}
	p, dir := ran(t, process.Request{Script: script})
	requireExited(t, p, 4)
	if got := strings.TrimSpace(content(t, dir.StdoutFile())); got != "from the script" {
		t.Errorf("stdout.log holds %q, want the line the script printed", got)
	}
}

func TestRunWithoutARequestFails(t *testing.T) {
	var log bytes.Buffer
	if err := Run(process.Dir(t.TempDir()), &log); err == nil {
		t.Error("Run returned no error for a directory without a request")
	}
}

// The command line that Command builds names the runner role and the
// directory; the cli package has the test that it is understood.
func TestCommand(t *testing.T) {
	cmd := Command("/opt/agent/remote-agent", process.Dir("/state/processes/X"))
	want := []string{"/opt/agent/remote-agent", "runner", "--process-dir", "/state/processes/X"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Errorf("got %q, want %q", cmd.Args, want)
	}
}
