package tracker

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/runner"
)

// The tracker needs a runner to start and the runner a command to run. The
// test binary plays both. Started with runnerVar set it is the real runner
// code for that process directory, and started with commandVar set it
// carries out the steps in it. No test needs a built agent or a shell.
const (
	runnerVar  = "TRACKER_TEST_RUNNER"
	commandVar = "TRACKER_TEST_COMMAND"
	// faultVar makes the runner stand-in misbehave.
	faultVar = "TRACKER_TEST_FAULT"
	// faultEndEarly makes the runner end before it reads its request.
	faultEndEarly = "end-early"
	// faultLinger makes the runner stay for a while after it has recorded
	// the outcome, as a runner on a slow machine does.
	faultLinger = "linger"
	// lingerFor is how long that is: long enough that the test acts on the
	// outcome while the runner is still there.
	lingerFor = 300 * time.Millisecond

	// standInLifetime bounds how long a command stand-in waits for a test to
	// let it go on, so that a failed test leaves nothing running.
	standInLifetime = 30 * time.Second
)

func TestMain(m *testing.M) {
	// The command is checked first: it inherits the environment of the
	// runner that started it, so both variables are set in it.
	if steps := os.Getenv(commandVar); steps != "" {
		os.Exit(commandStandIn(steps))
	}
	if dir := os.Getenv(runnerVar); dir != "" {
		os.Exit(runnerStandIn(dir))
	}
	os.Exit(m.Run())
}

func runnerStandIn(dir string) int {
	if os.Getenv(faultVar) == faultEndEarly {
		fmt.Fprintln(os.Stderr, "the runner stand-in ends early, as the test asked")
		return 7
	}
	if err := runner.Run(process.Dir(dir), os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if os.Getenv(faultVar) == faultLinger {
		time.Sleep(lingerFor)
	}
	return 0
}

// runnerCommand is what a tracker under test starts as the runner.
func runnerCommand(fault string) func(process.Dir) *exec.Cmd {
	return func(dir process.Dir) *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), runnerVar+"="+string(dir), faultVar+"="+fault,
			// A program built with the race detector sleeps for a second
			// before it exits, to let late reports out. The agent learns of
			// the end of a process from the exit of its runner, so that
			// sleep would show up as a late answer to every wait, which the
			// real runner, built without the detector, does not have.
			"GORACE=atexit_sleep_ms=0")
		return cmd
	}
}

// commandStandIn carries out steps separated by ";": "out:TEXT" and
// "err:TEXT" print, "await:PATH" waits until the file exists, and "exit:N"
// ends the process with a code.
func commandStandIn(steps string) int {
	for step := range strings.SplitSeq(steps, ";") {
		name, value, _ := strings.Cut(step, ":")
		switch name {
		case "out":
			fmt.Fprint(os.Stdout, value)
		case "err":
			fmt.Fprint(os.Stderr, value)
		case "await":
			if !awaitFile(value) {
				return 99
			}
		case "exit":
			code, _ := strconv.Atoi(value)
			return code
		}
	}
	return 0
}

func awaitFile(path string) bool {
	deadline := time.Now().Add(standInLifetime)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// standIn returns a request that runs the command stand-in with the steps.
func standIn(steps string) *process.Request {
	return &process.Request{
		ExpectedInstanceID: "instance-a",
		Argv:               []string{os.Args[0]},
		Env:                map[string]string{commandVar: steps},
	}
}
