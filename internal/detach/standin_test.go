package detach

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests of this package need real processes: an agent that starts a
// runner and is then killed. The test binary plays those parts itself. When
// it is started with roleVar set, TestMain runs that part instead of the
// tests.
//
// The parts talk to the test through marker files in one directory, because
// a detached process has no pipe back to anyone.
const (
	roleVar    = "DETACH_TEST_ROLE"
	dirVar     = "DETACH_TEST_DIR"
	optionsVar = "DETACH_TEST_OPTIONS"

	// standInLifetime bounds how long a stand-in lives when a test fails to
	// stop it, so that nothing is left running on the machine.
	standInLifetime = 60 * time.Second
	// markerTimeout is how long a test waits for a stand-in to report. It is
	// long because a hosted CI machine can take seconds to start a process.
	markerTimeout = 30 * time.Second
	pollInterval  = 10 * time.Millisecond
)

// Options a test can give the agent stand-in.
const (
	// optionListen makes the agent hold a listening socket, as the real
	// agent does.
	optionListen = "listen"
	// optionWaitGo makes the agent wait for the marker "go" before it starts
	// anything, so that the test can first place it in a job object.
	optionWaitGo = "wait-go"
	// optionNotify makes the agent survive interrupts and report them.
	optionNotify = "notify"
	// optionBreak makes the agent send a break event to its own console
	// once its children run. Windows only.
	optionBreak = "break"
)

// agentReport is the content of the marker "agent.json".
type agentReport struct {
	PID       int  `json:"pid"`
	PlainPID  int  `json:"plain_pid"`
	RunnerPID int  `json:"runner_pid"`
	SharesJob bool `json:"shares_job"`
	Port      int  `json:"port"`
}

func TestMain(m *testing.M) {
	dir := os.Getenv(dirVar)
	switch role := os.Getenv(roleVar); role {
	case "":
		os.Exit(m.Run())
	case "agent":
		os.Exit(agentStandIn(dir, strings.Split(os.Getenv(optionsVar), ",")))
	case "runner":
		os.Exit(runnerStandIn(dir))
	case "plain":
		os.Exit(plainStandIn(dir))
	default:
		fmt.Fprintf(os.Stderr, "unknown stand-in role %q\n", role)
		os.Exit(2)
	}
}

// standInCommand returns the command that runs this test binary as role.
func standInCommand(role, dir string, options ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	// A stand-in started by another stand-in must not inherit that one's
	// role.
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "DETACH_TEST_")
	})
	cmd.Env = append(env, roleVar+"="+role, dirVar+"="+dir, optionsVar+"="+strings.Join(options, ","))
	return cmd
}

// agentStandIn plays the agent: it starts one child the ordinary way, as a
// control that shows what happens without detaching, and one runner through
// Start. Then it waits to be killed.
func agentStandIn(dir string, options []string) int {
	if slices.Contains(options, optionWaitGo) && !waitForMarker(dir, "go", standInLifetime) {
		return fail("the marker go did not appear")
	}
	report := agentReport{PID: os.Getpid()}
	if slices.Contains(options, optionListen) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fail("listen: %v", err)
		}
		defer listener.Close()
		report.Port = listener.Addr().(*net.TCPAddr).Port
	}
	interrupts := make(chan os.Signal, 4)
	if slices.Contains(options, optionNotify) {
		signal.Notify(interrupts, interruptSignals...)
	}

	plain := standInCommand("plain", dir)
	if err := plain.Start(); err != nil {
		return fail("starting the plain child: %v", err)
	}
	report.PlainPID = plain.Process.Pid
	// Both children are waited for, as the real agent does. On Unix a child
	// that ended stays in the process table until its parent has done so.
	go func() { _ = plain.Wait() }()
	runner, result, err := Start(func() *exec.Cmd { return runnerCommand(dir) })
	if err != nil {
		return fail("starting the runner: %v", err)
	}
	go func() { _ = runner.Wait() }()
	report.RunnerPID = runner.Process.Pid
	report.SharesJob = result.SharesJob
	if err := writeJSONMarker(dir, "agent.json", report); err != nil {
		return fail("%v", err)
	}

	if slices.Contains(options, optionBreak) {
		if !waitForMarker(dir, "plain.started", standInLifetime) || !waitForMarker(dir, "runner.started", standInLifetime) {
			return fail("the children did not start")
		}
		if err := breakOwnConsole(); err != nil {
			return fail("sending the break event: %v", err)
		}
	}
	lifetime := time.After(standInLifetime)
	for {
		select {
		case received := <-interrupts:
			_ = writeMarker(dir, "agent.got-signal", received.String())
		case <-lifetime:
			return 0
		}
	}
}

// runnerCommand is the runner as the real agent would start it: the standard
// streams go nowhere, apart from stderr, which goes to a file.
func runnerCommand(dir string) *exec.Cmd {
	cmd := standInCommand("runner", dir)
	if stderr, err := os.Create(filepath.Join(dir, "runner.stderr")); err == nil {
		cmd.Stderr = stderr
	}
	return cmd
}

// runnerStandIn plays the runner. It reports that it runs, waits until the
// test releases it, which the test does after it has removed the agent, and
// then does work that a real runner does: it starts a command and records
// the result.
func runnerStandIn(dir string) int {
	interrupts := make(chan os.Signal, 4)
	signal.Notify(interrupts, interruptSignals...)
	go func() {
		for received := range interrupts {
			_ = writeMarker(dir, "runner.got-signal", received.String())
		}
	}()
	if err := writeJSONMarker(dir, "runner.started", describeSelf()); err != nil {
		return fail("%v", err)
	}
	if !waitForMarker(dir, "release", standInLifetime) {
		return fail("the marker release did not appear")
	}
	result, err := runnerWork(dir)
	if err != nil {
		return fail("the runner's work: %v", err)
	}
	if err := writeJSONMarker(dir, "runner.finished", result); err != nil {
		return fail("%v", err)
	}
	return 0
}

// plainStandIn is a process that only exists.
func plainStandIn(dir string) int {
	if err := writeMarker(dir, "plain.started", ""); err != nil {
		return fail("%v", err)
	}
	time.Sleep(standInLifetime)
	return 0
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	return 1
}

// writeMarker writes a marker under a temporary name and renames it, so that
// a reader never sees part of it.
func writeMarker(dir, name, content string) error {
	temporary := filepath.Join(dir, fmt.Sprintf(".%s.%d", name, os.Getpid()))
	if err := os.WriteFile(temporary, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, filepath.Join(dir, name))
}

func writeJSONMarker(dir, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeMarker(dir, name, string(data))
}

// waitForMarker reports whether the marker appeared within the timeout.
func waitForMarker(dir, name string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(pollInterval)
	}
}
