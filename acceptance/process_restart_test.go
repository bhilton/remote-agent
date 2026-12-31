package acceptance

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A tracked process does not depend on the agent that started it. When the
// agent is killed, the process keeps running and its output keeps being
// captured. An agent that is started afterwards reports the process, its
// exit code and its output, because all of that is read from disk.
//
// A response that was following the output breaks off abnormally when the
// agent dies, so the client can tell that from the normal end.
func TestProcessOutlivesTheAgent(t *testing.T) {
	covers(t, "REL-4", "PROC-2", "LOG-3", "ADR 0003", "ADR 0009", "ADR 0025")
	t.Parallel()
	bothModes(t, processOutlivesTheAgent)
}

func processOutlivesTheAgent(t *testing.T, mode agentMode) {
	configDir := t.TempDir()
	agent := mode.start(t, inConfigDir(configDir))
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("line:before", "await:"+hold.path, "line:after", "exit:6"),
	})
	reader, err := agent.Client.ProcessOutput(context.Background(), started.ID, client.Stdout, client.OutputOptions{Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	requireNext(t, reader, "before\n")

	agent.Kill()
	if rest, err := io.ReadAll(reader); err == nil || errors.Is(err, io.EOF) || interrupted(err) {
		t.Errorf("expected a broken stream after killing the agent, got %q (%v)", rest, err)
	}
	// The process goes on and finishes while no agent runs.
	hold.open()

	restarted := mode.start(t, inConfigDir(configDir))
	finished := waitFinished(t, restarted, started.ID)
	requireExited(t, finished, 6)
	if finished.ID != started.ID || finished.PID == 0 {
		t.Errorf("the new agent reports %+v, want the process that the first agent started", finished)
	}
	got := readOutput(t, restarted, started.ID, client.Stdout, client.OutputOptions{Offset: int64(len("before\n")), Follow: true})
	if got != "after\n" {
		t.Errorf("the output after the agent was killed is %q, want %q", got, "after\n")
	}
}

// An agent that is started while a process runs picks the process up: it
// can stop a process that another agent started.
func TestRestartedAgentStopsAProcess(t *testing.T) {
	covers(t, "REL-4", "PROC-5", "ADR 0029")
	t.Parallel()
	bothModes(t, restartedAgentStopsAProcess)
}

func restartedAgentStopsAProcess(t *testing.T, mode agentMode) {
	configDir := t.TempDir()
	agent := mode.start(t, inConfigDir(configDir))
	scratch := t.TempDir()
	asked, ready := filepath.Join(scratch, "asked"), filepath.Join(scratch, "ready")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("handle:"+asked, "mark:"+ready, "await:"+never.path),
	})
	awaitFile(t, ready)
	agent.Kill()

	restarted := mode.start(t, inConfigDir(configDir))
	picked, err := restarted.Client.Process(context.Background(), started.ID, client.ProcessOptions{})
	if err != nil || picked.State != client.StateRunning {
		t.Fatalf("the new agent reports %+v, %v; want the process running", picked, err)
	}
	stopProcess(t, restarted, started.ID)
	finished := waitFinished(t, restarted, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, false)
	if finished.ExitCode == nil || *finished.ExitCode != exitStopped {
		t.Errorf("exit code %s, want %d", describeExitCode(finished.ExitCode), exitStopped)
	}
}

// TestContainmentChangeKeepsRunner checks that a replacement can manage
// earlier work even when its own cgroup probe cannot admit new commands.
func TestContainmentChangeKeepsRunner(t *testing.T) {
	covers(t, "REL-4", "PROC-2", "PROC-5", "ADR 0051")
	if runtime.GOOS != "linux" {
		t.Skip("containment selection requires Linux")
	}
	t.Parallel()
	config := inConfigDir(t.TempDir())
	first := startAgent(t, config)
	requireGroupWarning(t, first)
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	hold := newGate(t)
	request := client.StartRequest{ExpectedInstanceID: first.InstanceID, RequestID: "survivor", Argv: steps("handle:"+filepath.Join(dir, "asked"), "mark:"+ready, "await:"+hold.path)}
	p := startProcess(t, first, request)
	awaitFile(t, ready)
	first.Kill()
	next := startAgent(t, config, withSetting("processes", map[string]any{"containment": client.ContainmentCgroup}))
	info, err := next.Client.Agent(t.Context())
	if err != nil || info.ProcessContainment != client.ContainmentCgroup {
		t.Fatalf("replacement agent: %+v (%v)", info, err)
	}
	requireRepeat(t, next, request, p.ID)
	stopProcess(t, next, p.ID)
	requireStopped(t, waitFinished(t, next, p.ID), client.OutcomeStopped, client.StopReasonClient, false)
}

// requireInterrupted fails the case unless the process finished as
// interrupted for the given reason, with no exit code.
func requireInterrupted(t *testing.T, p *client.Process, reason string) {
	t.Helper()
	if p.State != client.StateFinished || p.Outcome != client.OutcomeInterrupted || p.InterruptReason != reason || p.ExitCode != nil {
		t.Fatalf("process %s: state %q, outcome %q, reason %q, exit code %s, detail %q; want it interrupted for the reason %q with no exit code",
			p.ID, p.State, p.Outcome, p.InterruptReason, describeExitCode(p.ExitCode), p.Detail, reason)
	}
	if p.Detail == "" || p.FinishedAt == nil {
		t.Errorf("process %s: detail %q, finished_at %v; want an explanation and a time", p.ID, p.Detail, p.FinishedAt)
	}
}

// These recovery cases need the command to write a marker after runner
// loss. Windows closes the job on runner exit, so ask to keep its members.
// The Unix process group cases still exercise the default policy.
func survivorPolicy() string {
	if runtime.GOOS == "windows" {
		return client.LeftoverKeep
	}
	return ""
}

// When the runner of a process is lost, nothing can record how the command
// ended. The agent that started the runner notices and reports the process
// as interrupted to a waiting client.
func TestProcessWhoseRunnerIsLostIsInterrupted(t *testing.T) {
	covers(t, "PROC-2", "PROC-9", "ADR 0009", "ADR 0029")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	runnerPID, done := filepath.Join(scratch, "runner-pid"), filepath.Join(scratch, "done")
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		LeftoverChildren:   survivorPolicy(),
		Argv:               steps("ppid:"+runnerPID, "await:"+hold.path, "mark:"+done),
	})
	awaitFile(t, runnerPID)
	killRunner(t, runnerPID)

	finished := waitFinished(t, agent, started.ID)
	requireInterrupted(t, finished, client.InterruptRunnerLost)
	// The command went on without its runner. Nothing is left running when
	// the case ends.
	hold.open()
	awaitFile(t, done)
}

// killRunnerAndWait simulates runner loss while the agent is down.
// Kill can return before the runner exits, and the command writes its
// marker independently. Verify the lock changes hands before restart.
func killRunnerAndWait(t *testing.T, agent *Agent, id, pidFile string) {
	t.Helper()
	path := filepath.Join(agent.StateDir, "processes", id, "runner.lock")
	start := time.Now()
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("process %s after %s: %v", id, time.Since(start), err)
	}
	defer file.Close()

	free, err := probeRunnerLock(file)
	if err != nil {
		t.Fatalf("process %s probing %s before kill (elapsed %s): %v", id, path, time.Since(start), err)
	}
	if free {
		t.Fatalf("process %s: %s was free before kill (elapsed %s)", id, path, time.Since(start))
	}
	killRunner(t, pidFile)

	w := observe(caseContext(t), time.Now(), *helperLimit, time.Minute)
	defer w.cancel()
	for w.next() {
		free, err := probeRunnerLock(file)
		if err != nil {
			t.Fatalf("process %s probing %s after kill (%s): %v", id, path, w, err)
		}
		if free && !w.expired() {
			return
		}
	}
	t.Fatalf("process %s timed out waiting for release of %s (%s)", id, path, w)
}

// The same when the runner is lost while no agent runs: the agent that is
// started afterwards finds a process that is not finished and has no
// runner. The system was not restarted, so the reason is the lost runner.
func TestRunnerLostWhileTheAgentIsDown(t *testing.T) {
	covers(t, "REL-4", "PROC-2", "ADR 0023", "ADR 0029")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir))
	scratch := t.TempDir()
	runnerPID, done := filepath.Join(scratch, "runner-pid"), filepath.Join(scratch, "done")
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		LeftoverChildren:   survivorPolicy(),
		Argv:               steps("ppid:"+runnerPID, "await:"+hold.path, "mark:"+done),
	})
	awaitFile(t, runnerPID)
	agent.Kill()
	killRunnerAndWait(t, agent, started.ID, runnerPID)

	restarted := startAgent(t, inConfigDir(configDir))
	// No waiting: the agent settles this before it serves.
	found, err := restarted.Client.Process(context.Background(), started.ID, client.ProcessOptions{})
	if err != nil {
		t.Fatal(err)
	}
	requireInterrupted(t, found, client.InterruptRunnerLost)
	hold.open()
	awaitFile(t, done)
}

// simulatedBoot makes an agent report the given boot identity, which only
// developer mode allows. Two agents with different values stand for the
// same machine before and after a restart of the system.
func simulatedBoot(id string) setupOption {
	return withSetting("developer", map[string]any{"boot_id": id})
}

// After a restart of the system, a process that had not finished is
// reported as interrupted, for the reason that the system was restarted. A
// process that had finished keeps its outcome. The restart is simulated:
// the boot identity changes, and the runner is gone as everything is after
// a real one.
func TestProcessIsInterruptedByAReboot(t *testing.T) {
	covers(t, "REL-2", "ADR 0003", "ADR 0023", "ADR 0029")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir), simulatedBoot("before-the-restart"))
	scratch := t.TempDir()
	runnerPID, done := filepath.Join(scratch, "runner-pid"), filepath.Join(scratch, "done")
	hold := newGate(t)
	// A signal-like code alone says nothing about whether a reboot ended the work.
	earlier := make(map[string]int64)
	for _, code := range []int64{0, 5, 143} {
		p := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:" + strconv.FormatInt(code, 10))})
		requireExited(t, waitFinished(t, agent, p.ID), code)
		earlier[p.ID] = code
	}
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		LeftoverChildren:   survivorPolicy(),
		Argv:               steps("line:before", "ppid:"+runnerPID, "await:"+hold.path, "mark:"+done),
	})
	awaitFile(t, runnerPID)
	agent.Kill()
	killRunnerAndWait(t, agent, started.ID, runnerPID)
	hold.open()
	awaitFile(t, done)

	restarted := startAgent(t, inConfigDir(configDir), simulatedBoot("after-the-restart"))
	found, err := restarted.Client.Process(context.Background(), started.ID, client.ProcessOptions{})
	if err != nil {
		t.Fatal(err)
	}
	requireInterrupted(t, found, client.InterruptReboot)
	// What the process wrote before the restart is still there (REL-1).
	if got := readOutput(t, restarted, started.ID, client.Stdout, client.OutputOptions{}); got != "before\n" {
		t.Errorf("the output of the interrupted process is %q, want %q", got, "before\n")
	}
	for id, code := range earlier {
		kept, err := restarted.Client.Process(context.Background(), id, client.ProcessOptions{})
		if err != nil {
			t.Fatal(err)
		}
		requireExited(t, kept, code)
		if kept.ID != id || kept.FinishedAt == nil || kept.InterruptReason != "" {
			t.Errorf("unexpected settlement for %s: %+v", id, kept)
		}
	}
}

// A process whose runner is alive is not interrupted, whatever the boot
// identity says: a runner cannot outlive a restart of the system, so the
// identity must be what is wrong.
func TestLivingRunnerIsBelievedOverTheBootIdentity(t *testing.T) {
	covers(t, "REL-4", "ADR 0023", "ADR 0029")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir), simulatedBoot("one"))
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:6")})
	waitRunning(t, agent, started.ID)
	agent.Kill()

	restarted := startAgent(t, inConfigDir(configDir), simulatedBoot("another"))
	hold.open()
	requireExited(t, waitFinished(t, restarted, started.ID), 6)
}
