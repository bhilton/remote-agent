package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/buildinfo"
	"github.com/bhilton/remote-agent/internal/detach"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/testproc"
)

// The tests need a runner and a command for it to run. The test binary plays
// both. Started with runnerVar set, it is the real runner code for that
// process directory; started with commandVar set, it carries out the steps
// in it. That behaves the same on every operating system, which a shell
// command would not.
//
// The runner is always a process of its own, started the way the agent
// starts it. On Windows a runner asks its process tree to stop with a break
// event on its console, and the event reaches every process on that console.
// A runner inside the test process would send it to the test, to the go
// command and to the shell that started them.
const (
	runnerVar  = "RUNNER_TEST_RUNNER"
	commandVar = "RUNNER_TEST_COMMAND"

	// standInLifetime bounds how long a command stand-in waits for a test,
	// so that a failed test leaves nothing running for long.
	standInLifetime = 30 * time.Second
	// testTimeout is how long a test waits for something that should take
	// milliseconds. It is long because hosted CI machines can stall for
	// seconds.
	testTimeout = 30 * time.Second
	// handledExit is the exit code of a stand-in that ended because it was
	// asked to stop.
	handledExit = 21
)

var testRunner = Run

func TestMain(m *testing.M) {
	// The command is checked first: it inherits the environment of the
	// runner that started it, so both variables are set in it.
	if steps := os.Getenv(commandVar); steps != "" {
		os.Exit(commandStandIn(steps))
	}
	if dir := os.Getenv(runnerVar); dir != "" {
		if err := testRunner(process.Dir(dir), os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// commandStandIn carries out steps separated by ";". A step is a name, a
// colon and a value:
//
//	out:TEXT, err:TEXT  print
//	args                print the arguments as JSON
//	env:NAME            print a variable or fail if unset
//	cwd                 print the working directory
//	touch:PATH          create the file at PATH
//	pid:PATH            write the process ID to the file at PATH
//	await:PATH          wait until the file at PATH exists
//	handle:PATH         write the signal if PATH is set and end
//	                    the process with handledExit
//	ignore:PATH         write the signal to PATH but continue
//	spawn:STEPS         start another stand-in and go on without waiting for
//	                    it; its steps are separated by "|"
//	die                 end the way a crash does
//	exit:N              end with a code
//
// Steps that only one operating system has are in platformStep.
func commandStandIn(steps string) int {
	for step := range strings.SplitSeq(steps, ";") {
		name, value, _ := strings.Cut(step, ":")
		switch name {
		case "out":
			fmt.Fprint(os.Stdout, value)
		case "err":
			fmt.Fprint(os.Stderr, value)
		case "args":
			_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		case "env":
			variable, ok := os.LookupEnv(value)
			if !ok {
				fmt.Fprintln(os.Stderr, "unset variable:", value)
				return 96
			}
			fmt.Fprint(os.Stdout, variable)
		case "cwd":
			dir, _ := os.Getwd()
			fmt.Fprint(os.Stdout, dir)
		case "touch":
			writeFile(value, "")
		case "pid":
			writeFile(value, strconv.Itoa(os.Getpid()))
		case "await":
			if !awaitFile(value, standInLifetime) {
				return 99
			}
		case "handle", "ignore":
			onStopRequest(value, name == "handle")
		case "spawn":
			if err := spawn(value, nil); err != nil {
				fmt.Fprintln(os.Stderr, "spawn:", err)
				return 98
			}
		case "die":
			dieAbnormally()
		case "exit":
			code, _ := strconv.Atoi(value)
			return code
		default:
			if code, handled := platformStep(name, value); handled {
				if code != 0 {
					return code
				}
				continue
			}
			fmt.Fprintln(os.Stderr, "unknown step", name)
			return 97
		}
	}
	return 0
}

// onStopRequest records each graceful stop request: the
// termination signal on Unix and a console break event on Windows, which Go
// delivers as an interrupt.
func onStopRequest(path string, exit bool) {
	requests := make(chan os.Signal, 4)
	signal.Notify(requests, os.Interrupt, syscall.SIGTERM)
	go func() {
		for sig := range requests {
			if path != "" {
				writeFile(path, sig.String())
			}
			if exit {
				os.Exit(handledExit)
			}
		}
	}()
}

// spawn starts another stand-in with the given steps and does not wait for
// it. The new process inherits where the output goes, so it is part of
// whatever tree its parent is in.
func spawn(steps string, prepare func(*exec.Cmd)) error {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), commandVar+"="+strings.ReplaceAll(steps, "|", ";"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if prepare != nil {
		prepare(cmd)
	}
	return cmd.Start()
}

// writeFile writes a file under a temporary name and renames it, so that a
// reader never sees part of it.
func writeFile(path, content string) {
	temporary := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := os.WriteFile(temporary, []byte(content), 0o600); err == nil {
		_ = os.Rename(temporary, path)
	}
}

func awaitFile(path string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// standIn returns a request that runs the stand-in with the given steps.
func standIn(steps string, arguments ...string) process.Request {
	return process.Request{
		Argv: append([]string{os.Args[0]}, arguments...),
		Env:  map[string]string{commandVar: steps},
	}
}

// testID names the one process of a test.
const testID = "01ARYZ6S410000000000000000"

// recorded records the request in a store of its own and returns the
// process directory.
func recorded(t *testing.T, request process.Request) process.Dir {
	t.Helper()
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	store := process.NewStore(filepath.Join(t.TempDir(), "processes"))
	dir, err := store.Create(testID, &request, time.Now().UTC(), "")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// runnerUnderTest is a runner that a test started for one process.
type runnerUnderTest struct {
	t      *testing.T
	dir    process.Dir
	cmd    *exec.Cmd
	exited chan struct{}
	// pidFiles are files that stand-ins write their process IDs to. The
	// processes are waited for when the test ends.
	pidFiles []string
}

// startRunner starts a runner for the process in dir, detached as the agent
// starts it. What the runner prints goes to runner.log, as with the agent.
func startRunner(t *testing.T, dir process.Dir) *runnerUnderTest {
	t.Helper()
	r := &runnerUnderTest{t: t, dir: dir, exited: make(chan struct{})}
	log, err := os.OpenFile(dir.RunnerLogFile(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	r.cmd, _, err = detach.Start(func() *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		// Without the setting, a binary built with the race detector sleeps
		// for a second before it exits.
		cmd.Env = append(os.Environ(), runnerVar+"="+string(dir), "GORACE=atexit_sleep_ms=0")
		cmd.Stderr = log
		return cmd
	})
	if err != nil {
		t.Fatalf("starting the runner: %v", err)
	}
	go func() {
		_ = r.cmd.Wait()
		close(r.exited)
	}()
	t.Cleanup(r.cleanup)
	return r
}

// cleanup ends whatever the test left running. On Windows a running program
// keeps its binary and its files in use, and the temporary directories
// could not be removed.
func (r *runnerUnderTest) cleanup() {
	select {
	case <-r.exited:
	default:
		_ = r.dir.RequestStop(time.Now().UTC())
		select {
		case <-r.exited:
		case <-time.After(testTimeout):
			_ = r.cmd.Process.Kill()
			<-r.exited
		}
	}
	for _, path := range r.pidFiles {
		if pid := r.pidIn(path); pid != 0 {
			if leftover, err := os.FindProcess(pid); err == nil {
				_ = leftover.Kill()
			}
			testproc.WaitGone(pid, testTimeout)
		}
	}
	if r.t.Failed() {
		r.t.Logf("the runner's log: %q", content(r.t, r.dir.RunnerLogFile()))
	}
}

func (r *runnerUnderTest) pidIn(path string) int {
	data, _ := os.ReadFile(path)
	pid, _ := strconv.Atoi(string(data))
	return pid
}

// await fails the test when the file does not appear.
func (r *runnerUnderTest) await(path string) {
	r.t.Helper()
	if !awaitFile(path, testTimeout) {
		r.t.Fatalf("%s did not appear within %s", filepath.Base(path), testTimeout)
	}
}

func (r *runnerUnderTest) exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// finish waits until the runner has exited and returns what the records say
// then. A runner that fails, or that the race detector found a race in,
// fails the test.
func (r *runnerUnderTest) finish() *process.Process {
	r.t.Helper()
	select {
	case <-r.exited:
	case <-time.After(testTimeout):
		r.t.Fatalf("the runner was still running after %s", testTimeout)
	}
	if code := r.cmd.ProcessState.ExitCode(); code != 0 {
		r.t.Fatalf("the runner ended with exit code %d; its log: %q", code, content(r.t, r.dir.RunnerLogFile()))
	}
	p, err := r.dir.Load()
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// ran records the request, runs a runner on it and returns what the records
// say afterwards.
func ran(t *testing.T, request process.Request) (*process.Process, process.Dir) {
	t.Helper()
	dir := recorded(t, request)
	return startRunner(t, dir).finish(), dir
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

func TestRunPWD(t *testing.T) {
	t.Setenv("PWD", "inherited")
	cwd := t.TempDir()
	check := func(dir, name, value, want string) {
		t.Helper()
		// standIn always supplies an unrelated environment variable.
		request := standIn("env:PWD")
		request.Cwd = dir
		if name != "" {
			request.Env[name] = value
		}
		p, files := ran(t, request)
		requireExited(t, p, 0)
		if got := content(t, files.StdoutFile()); got != want {
			t.Errorf("PWD = %q, want %q", got, want)
		}
	}

	check("", "", "", "inherited")
	check(cwd, "PWD", "explicit", "explicit")
	check(cwd, "PWD", "", "")
	if runtime.GOOS == "windows" {
		check(cwd, "", "", "inherited")
		check(cwd, "Pwd", "explicit", "explicit")
		return
	}

	check(cwd, "", "", cwd)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(cwd, link); err != nil {
		t.Fatal(err)
	}
	check(link+"/.", "", "", link)
	if err := os.Unsetenv("PWD"); err != nil {
		t.Fatal(err)
	}
	check(cwd, "", "", cwd)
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
			p, dir := ran(t, request)
			if record, err := dir.ReadRequest(); err != nil || record.RunnerVersion != buildinfo.Version {
				t.Error("failed start lost runner version")
			}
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

// The command line that Command builds names the runner role, directory
// and selected mechanism; the cli package has the test that it is understood.
func TestCommand(t *testing.T) {
	cmd := Command("/opt/agent/remote-agent", process.Dir("/state/processes/X"), "cgroup")
	want := []string{"/opt/agent/remote-agent", "runner", "--process-dir", "/state/processes/X", "--containment", "cgroup"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Errorf("got %q, want %q", cmd.Args, want)
	}
}

func setRunnerVersion(t *testing.T, dir process.Dir, value string) {
	t.Helper()
	path := filepath.Join(string(dir), "request.json")
	var record map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content(t, path)), &record); err != nil {
		t.Fatal(err)
	}
	if value == "" {
		delete(record, "runner_version")
	} else {
		record["runner_version"] = json.RawMessage(value)
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseUnverifiedRunnerVersion(t *testing.T) {
	for name, value := range map[string]string{"mismatch": `"other-release"`, "missing": "", "empty": `""`, "null": "null", "wrong type": "42"} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "ran")
			request := standIn("touch:" + marker)
			request.RequestID = "repeat"
			dir := recorded(t, request)
			before, err := dir.ReadRequest()
			if err != nil {
				t.Fatal(err)
			}
			setRunnerVersion(t, dir, value)
			r := startRunner(t, dir)
			p := r.finish()
			if r.exists(marker) || p.PID != 0 || !p.StartedAt.IsZero() {
				t.Error("command ran")
			}
			if p.Outcome != process.OutcomeStartFailed || p.Detail == "" || strings.Contains(p.Detail, "other-release") || strings.Contains(p.Detail, buildinfo.Version) {
				t.Errorf("unexpected outcome %q (%q)", p.Outcome, p.Detail)
			}
			after, err := dir.ReadRequest()
			if err != nil || after.Fingerprint != before.Fingerprint || p.RequestID != request.RequestID || !reflect.DeepEqual(p.Argv, request.Argv) {
				t.Errorf("lost request details: %+v (%v)", p, err)
			}
		})
	}
}

func TestRunnerVersionMismatchRespectsStopAndVerdict(t *testing.T) {
	for _, prior := range []string{"stop", "verdict"} {
		t.Run(prior, func(t *testing.T) {
			dir := recorded(t, standIn("exit:1"))
			setRunnerVersion(t, dir, `"other-release"`)
			if prior == "stop" {
				if err := dir.RequestStop(time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				requireStopped(t, startRunner(t, dir).finish(), process.OutcomeStopped, process.StopClient, false)
				return
			}
			if err := dir.WriteVerdict(process.Verdict{Time: time.Now().UTC(), Outcome: process.OutcomeInterrupted}); err != nil {
				t.Fatal(err)
			}
			r := startRunner(t, dir)
			if p := r.finish(); p.Outcome != process.OutcomeInterrupted || r.exists(filepath.Join(string(dir), "runner.ndjson")) {
				t.Errorf("runner acted despite verdict: %+v", p)
			}
		})
	}
}
