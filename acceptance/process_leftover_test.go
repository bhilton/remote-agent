package acceptance

import (
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A program that the command started and that is still running when the
// command ends is stopped. The process is finished once it is gone, with the
// exit code of the command, and the record says how many were stopped.
func TestLeftoverProcessesAreStopped(t *testing.T) {
	covers(t, "PROC-11", "ADR 0018")
	t.Parallel()
	agent := startAgent(t)
	address := filepath.Join(t.TempDir(), "address")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("spawn:listen:"+address+"|await:"+never.path, "await:"+address, "exit:4"),
	})
	if started.LeftoverChildren != client.LeftoverStop || started.GraceSeconds != 10 {
		t.Errorf("leftover_children is %q and grace_seconds %d, want the defaults stop and 10", started.LeftoverChildren, started.GraceSeconds)
	}

	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 4)
	if finished.LeftoverChildrenStopped != 1 {
		t.Errorf("leftover_children_stopped is %d, want 1", finished.LeftoverChildrenStopped)
	}
	if finished.Stop != nil {
		t.Errorf("stop is %+v, want none: nobody stopped the process", finished.Stop)
	}
	if running(t, address) {
		t.Error("the program that the command left behind is still running after the process finished")
	}
}

// A leftover program that does not end when asked is ended by force after
// the grace period of the process.
func TestLeftoverProcessesThatDoNotEndAreKilled(t *testing.T) {
	covers(t, "PROC-11", "ADR 0018")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	asked, address := filepath.Join(scratch, "asked"), filepath.Join(scratch, "address")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("spawn:ignore:"+asked+"|listen:"+address+"|await:"+never.path, "await:"+address, "exit:4"),
		GraceSeconds:       client.Seconds(1),
	})

	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 4)
	if finished.LeftoverChildrenStopped != 1 || !exists(asked) {
		t.Errorf("leftover_children_stopped is %d, the program was asked to stop: %v; want 1 and true", finished.LeftoverChildrenStopped, exists(asked))
	}
	if running(t, address) {
		t.Error("the program that the command left behind is still running after the process finished")
	}
}

// A request can ask to keep what the command leaves behind. The process is
// then finished when the command ends, and the program goes on.
func TestLeftoverProcessesAreKeptOnRequest(t *testing.T) {
	covers(t, "PROC-11", "ADR 0018")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	address, done := filepath.Join(scratch, "address"), filepath.Join(scratch, "done")
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("spawn:listen:"+address+"|await:"+hold.path+"|mark:"+done, "await:"+address, "exit:4"),
		LeftoverChildren:   client.LeftoverKeep,
	})

	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 4)
	if finished.LeftoverChildren != client.LeftoverKeep || finished.LeftoverChildrenStopped != 0 {
		t.Errorf("leftover_children is %q with %d stopped, want keep and none stopped", finished.LeftoverChildren, finished.LeftoverChildrenStopped)
	}
	if !running(t, address) {
		t.Error("the program that the command left behind is gone although the request asked to keep it")
	}
	// Nothing is left running when the case ends.
	hold.open()
	awaitFile(t, done)
}
