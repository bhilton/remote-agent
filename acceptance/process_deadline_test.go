package acceptance

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A process that is still running at its deadline is stopped in the same
// way as by a stop request: asked first, and reported as timed out.
func TestProcessPastItsDeadlineIsStopped(t *testing.T) {
	covers(t, "PROC-6", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	asked := filepath.Join(t.TempDir(), "asked")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("handle:"+asked, "await:"+never.path),
		TimeoutSeconds:     1,
	})
	if started.TimeoutSeconds != 1 {
		t.Errorf("timeout_seconds is %d, want the 1 of the request", started.TimeoutSeconds)
	}

	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeTimedOut, client.StopReasonTimeout, false)
	if finished.ExitCode == nil || *finished.ExitCode != exitStopped {
		t.Errorf("exit code %s, want %d, with which the program ends when it is asked to stop", describeExitCode(finished.ExitCode), exitStopped)
	}
	// The deadline counts from the start of the command.
	if ran := finished.Stop.RequestedAt.Sub(*finished.StartedAt); ran < 900*time.Millisecond {
		t.Errorf("the deadline of one second passed %s after the command was started", ran)
	}
}

// At the deadline, a process that does not end when asked is ended by force
// after its grace period, like one that a client stops.
func TestProcessPastItsDeadlineIsKilledWhenItDoesNotEnd(t *testing.T) {
	covers(t, "PROC-6", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	asked, address := filepath.Join(scratch, "asked"), filepath.Join(scratch, "address")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("ignore:"+asked, "listen:"+address, "await:"+never.path),
		TimeoutSeconds:     1,
		GraceSeconds:       client.Seconds(1),
	})

	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeTimedOut, client.StopReasonTimeout, true)
	if finished.ExitCode != nil || !exists(asked) {
		t.Errorf("exit code %s, asked to stop: %v; want no exit code for a program that was asked and then ended by force",
			describeExitCode(finished.ExitCode), exists(asked))
	}
	if running(t, address) {
		t.Error("the program is still running after the process finished")
	}
}

// A process that ends before its deadline is not touched by it.
func TestProcessThatEndsBeforeItsDeadline(t *testing.T) {
	covers(t, "PROC-6")
	t.Parallel()
	agent := startAgent(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:3"), TimeoutSeconds: 3600})
	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 3)
	if finished.Stop != nil || finished.TimeoutSeconds != 3600 {
		t.Errorf("stop is %+v and timeout_seconds %d, want no stop and the 3600 of the request", finished.Stop, finished.TimeoutSeconds)
	}
}

// The runner enforces the deadline, so it applies while no agent runs. The
// agent that is started afterwards reports what happened.
func TestDeadlineAppliesWhileTheAgentIsDown(t *testing.T) {
	covers(t, "PROC-6", "REL-4", "ADR 0009")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir))
	asked := filepath.Join(t.TempDir(), "asked")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("handle:"+asked, "await:"+never.path),
		TimeoutSeconds:     2,
	})
	waitRunning(t, agent, started.ID)
	agent.Kill()
	// The program is asked to stop while there is no agent.
	awaitFile(t, asked)

	restarted := startAgent(t, inConfigDir(configDir))
	finished := waitFinished(t, restarted, started.ID)
	requireStopped(t, finished, client.OutcomeTimedOut, client.StopReasonTimeout, false)
	if finished.ExitCode == nil || *finished.ExitCode != exitStopped {
		t.Errorf("exit code %s, want %d", describeExitCode(finished.ExitCode), exitStopped)
	}
}
