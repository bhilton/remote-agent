//go:build unix

package detach

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// interruptSignals are what a terminal sends to the processes attached to
// it: an interrupt for Ctrl+C and a hang-up when it closes.
var interruptSignals = []os.Signal{syscall.SIGINT, syscall.SIGHUP}

func breakOwnConsole() error {
	return errors.New("break events exist only on Windows")
}

// describeSelf reports the runner's session and process group.
func describeSelf() map[string]any {
	session, _ := unix.Getsid(0)
	return map[string]any{"pid": os.Getpid(), "session": session, "process_group": unix.Getpgrp()}
}

// runnerWork starts a command and returns its output.
func runnerWork(string) (map[string]any, error) {
	output, err := exec.Command("sh", "-c", "echo done").Output()
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": string(output)}, nil
}

// waitUntilGone reports whether the process ended within the timeout.
func waitUntilGone(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(pollInterval)
	}
}

// ownProcessGroup starts the agent stand-in as the leader of a process
// group, the way a shell starts a job, so that the test can signal the group
// without signalling itself.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func requireRunnerWorked(t *testing.T, result map[string]any) {
	t.Helper()
	if output, _ := result["output"].(string); strings.TrimSpace(output) != "done" {
		t.Errorf("the runner's command printed %q, want done", output)
	}
}

// Killing the agent and everything in its process group leaves the runner
// running, and the runner then still does its work. The runner holds no copy
// of the agent's listening socket.
func TestRunnerOutlivesKilledAgent(t *testing.T) {
	agent := startAgentStandIn(t, ownProcessGroup, optionListen)
	report := agent.awaitReport()

	var started struct {
		PID, Session, ProcessGroup int
	}
	agent.readJSON("runner.started", &started)
	if started.Session != report.RunnerPID {
		t.Errorf("the runner is in session %d, want a session of its own (%d)", started.Session, report.RunnerPID)
	}

	if err := syscall.Kill(-report.PID, syscall.SIGKILL); err != nil {
		t.Fatalf("killing the agent's process group: %v", err)
	}
	agent.waitExited()
	// The control: a child that was started the ordinary way is in the
	// agent's process group and dies with it.
	requireGone(t, "the plain child", report.PlainPID)
	requirePortFree(t, report.Port)

	requireRunnerWorked(t, agent.releaseRunner())
}

// An interrupt and a hang-up sent to the agent's process group, which is
// what a terminal does on Ctrl+C and when it closes, do not reach the
// runner.
func TestTerminalSignalsDoNotReachRunner(t *testing.T) {
	agent := startAgentStandIn(t, ownProcessGroup, optionNotify)
	report := agent.awaitReport()

	for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if err := syscall.Kill(-report.PID, sent); err != nil {
			t.Fatalf("sending %s to the agent's process group: %v", sent, err)
		}
	}
	// The controls: the agent reports the signal, and the plain child, which
	// does not handle it, dies of it.
	agent.await("agent.got-signal")
	requireGone(t, "the plain child", report.PlainPID)

	requireRunnerWorked(t, agent.releaseRunner())
	if agent.has("runner.got-signal") {
		t.Errorf("the runner received %s, which was sent to the agent's process group", agent.read("runner.got-signal"))
	}
}
