package acceptance

import (
	"context"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A stop request asks the process to end. A process that reacts ends by
// itself within the grace period, and its own exit code is reported. The
// request is safe to repeat.
func TestStopAsksTheProcessToEnd(t *testing.T) {
	covers(t, "PROC-5", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	asked, ready := filepath.Join(scratch, "asked"), filepath.Join(scratch, "ready")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("handle:"+asked, "mark:"+ready, "await:"+never.path),
		GraceSeconds:       client.Seconds(30),
	})
	if started.GraceSeconds != 30 || started.Stop != nil {
		t.Errorf("the started process has grace_seconds %d and stop %+v, want 30 and none", started.GraceSeconds, started.Stop)
	}
	awaitFile(t, ready)

	stopping := stopProcess(t, agent, started.ID)
	if stopping.Stop == nil || stopping.Stop.Reason != client.StopReasonClient {
		t.Errorf("right after the request, stop is %+v, want it on record with the reason client", stopping.Stop)
	}
	// The first request stands; a second one changes nothing.
	if _, _, err := agent.Client.StopProcess(context.Background(), started.ID); err != nil {
		t.Errorf("a repeated stop request: %v", err)
	}

	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, false)
	if finished.ExitCode == nil || *finished.ExitCode != exitStopped {
		t.Errorf("exit code %s, want %d, with which the program ends when it is asked to stop", describeExitCode(finished.ExitCode), exitStopped)
	}
	if !exists(asked) {
		t.Error("the program did not receive the request to stop")
	}
	if !finished.Stop.RequestedAt.Equal(stopping.Stop.RequestedAt) {
		t.Errorf("the stop was asked for at %s, then at %s; the first request must stand", stopping.Stop.RequestedAt, finished.Stop.RequestedAt)
	}

	// A stop request for a process that has finished asks nothing and
	// leaves the outcome as it is.
	after, requested, err := agent.Client.StopProcess(context.Background(), started.ID)
	if err != nil || requested || after.Outcome != client.OutcomeStopped {
		t.Errorf("a stop request after the end: requested %v, process %+v, error %v; want the finished process and nothing asked", requested, after, err)
	}
}

// A process that does not end when asked is ended by force once the grace
// period has passed. Its exit code is then not its own and is not reported.
func TestStopKillsAProcessThatDoesNotEnd(t *testing.T) {
	covers(t, "PROC-5", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	asked, address := filepath.Join(scratch, "asked"), filepath.Join(scratch, "address")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("ignore:"+asked, "listen:"+address, "await:"+never.path),
		GraceSeconds:       client.Seconds(1),
	})
	awaitFile(t, address)
	stopProcess(t, agent, started.ID)

	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, true)
	if finished.ExitCode != nil {
		t.Errorf("exit code %d, want none for a program that was ended by force", *finished.ExitCode)
	}
	if !exists(asked) {
		t.Error("the program was not asked to stop before it was ended by force")
	}
	if took := finished.FinishedAt.Sub(finished.Stop.RequestedAt); took < 900*time.Millisecond {
		t.Errorf("the program was ended %s after the request, before its grace period of one second had passed", took)
	}
	if running(t, address) {
		t.Error("the program is still running after the process finished")
	}
}

// With a grace period of zero nothing is asked: everything is ended by
// force at once.
func TestStopWithoutAGracePeriodKillsAtOnce(t *testing.T) {
	covers(t, "PROC-5", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	asked, ready := filepath.Join(scratch, "asked"), filepath.Join(scratch, "ready")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("handle:"+asked, "mark:"+ready, "await:"+never.path),
		GraceSeconds:       client.Seconds(0),
	})
	awaitFile(t, ready)
	stopProcess(t, agent, started.ID)

	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, true)
	if finished.GraceSeconds != 0 {
		t.Errorf("grace_seconds is %d, want the 0 of the request", finished.GraceSeconds)
	}
	if exists(asked) {
		t.Error("the program was asked to stop although the grace period is zero")
	}
}

// A stop request can arrive after the command has ended by itself, while
// what it left behind is still being stopped. The stop is asked for and
// stays on record. It does not end what is left by force before the grace
// period is over, and the outcome stays that of the command, which ended by
// itself.
func TestStopAfterTheCommandHasEnded(t *testing.T) {
	covers(t, "PROC-5", "PROC-11", "ADR 0031")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	asked, address, done := filepath.Join(scratch, "asked"), filepath.Join(scratch, "address"), filepath.Join(scratch, "done")
	release := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("spawn:ignore:"+asked+"|listen:"+address+"|await:"+release.path+"|mark:"+done, "await:"+address, "exit:4"),
		GraceSeconds:       client.Seconds(60),
	})
	// The program that is left is asked to end only once the command has
	// ended.
	awaitFile(t, asked)

	stopping := stopProcess(t, agent, started.ID)
	if stopping.State != client.StateRunning || stopping.Stop == nil || stopping.Stop.Reason != client.StopReasonClient {
		t.Fatalf("right after the request: state %q with stop %+v, want running with the stop on record for the reason client", stopping.State, stopping.Stop)
	}

	// The runner has counted the child, but only the final outcome
	// publishes that count. A late stop leaves the original grace intact.
	if stopping.LeftoverChildrenStopped != 0 || stopping.Stop.Forced {
		t.Fatalf("during grace: leftover count %d, forced %t", stopping.LeftoverChildrenStopped, stopping.Stop.Forced)
	}
	release.open()
	finished := waitFinished(t, agent, started.ID)
	requireExited(t, finished, 4)
	if finished.Stop == nil || finished.Stop.Reason != client.StopReasonClient || finished.Stop.Forced {
		t.Fatalf("the finished process has stop %+v, want the stop that was asked for, without force", finished.Stop)
	}
	if !finished.Stop.RequestedAt.Equal(stopping.Stop.RequestedAt) {
		t.Errorf("the stop was asked for at %s, then at %s; the request must stand", stopping.Stop.RequestedAt, finished.Stop.RequestedAt)
	}
	if finished.LeftoverChildrenStopped != 1 {
		t.Errorf("leftover_children_stopped is %d, want 1", finished.LeftoverChildrenStopped)
	}
	if !exists(done) {
		t.Error("the program that the command left behind did not reach its end: it was ended by force within the grace period")
	}
}

// A stop reaches everything the command started, not only the command: the
// request to end, and the forced end after the grace period.
func TestStopReachesTheWholeTree(t *testing.T) {
	covers(t, "PROC-5", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	scratch := t.TempDir()
	childAsked, childAddress := filepath.Join(scratch, "child-asked"), filepath.Join(scratch, "child-address")
	asked := filepath.Join(scratch, "asked")
	never := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv: steps(
			"spawn:ignore:"+childAsked+"|listen:"+childAddress+"|await:"+never.path,
			"ignore:"+asked, "await:"+childAddress, "await:"+never.path),
		GraceSeconds: client.Seconds(1),
	})
	awaitFile(t, childAddress)
	if !running(t, childAddress) {
		t.Fatal("the program that the command started is not running")
	}
	stopProcess(t, agent, started.ID)

	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, true)
	if !exists(asked) || !exists(childAsked) {
		t.Errorf("asked to stop: the command %v, the program it started %v; want both", exists(asked), exists(childAsked))
	}
	if running(t, childAddress) {
		t.Error("the program that the command started is still running after the process finished")
	}
}

// A stop request names a process and has no parameters. What the agent does
// not understand it refuses, and then asks nothing of the process.
func TestInvalidStopRequestsAreRefused(t *testing.T) {
	covers(t, "ADR 0012", "ADR 0014")
	t.Parallel()
	agent := startAgent(t)
	hold := newGate(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:"+hold.path, "exit:3")})
	stop := "/v1/processes/" + started.ID + "/stop"
	cases := map[string]struct {
		path, body string
		status     int
		code       string
	}{
		"unknown process": {"/v1/processes/01ARYZ6S410000000000000000/stop", "", http.StatusNotFound, "process_not_found"},
		"unknown field":   {stop, `{"grace_seconds": 0}`, http.StatusBadRequest, "invalid_request"},
		"not an object":   {stop, `[]`, http.StatusBadRequest, "invalid_request"},
		"query parameter": {stop + "?force=true", "", http.StatusBadRequest, "invalid_request"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			status, code := sendRaw(t, agent, http.MethodPost, tc.path, tc.body)
			if status != tc.status || code != tc.code {
				t.Errorf("got status %d with code %q, want %d with %q", status, code, tc.status, tc.code)
			}
		})
	}
	requireUnknown(t, agent, "01ARYZ6S410000000000000000")
	// None of the refused requests stopped the process.
	hold.open()
	requireExited(t, waitFinished(t, agent, started.ID), 3)

	// An empty object is the same as no body.
	second := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:" + newGate(t).path), GraceSeconds: client.Seconds(0)})
	waitRunning(t, agent, second.ID)
	if status, code := sendRaw(t, agent, http.MethodPost, "/v1/processes/"+second.ID+"/stop", `{}`); status != http.StatusAccepted {
		t.Errorf("a stop request with an empty object got status %d with code %q, want 202", status, code)
	}
	requireStopped(t, waitFinished(t, agent, second.ID), client.OutcomeStopped, client.StopReasonClient, true)
}

// Stop requests for one process that arrive at the same moment are all
// answered, and every answer names the same stop: the first request stands.
func TestStopRequestsAtTheSameMoment(t *testing.T) {
	covers(t, "PROC-5", "ADR 0029")
	t.Parallel()
	agent := startAgent(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("await:" + newGate(t).path),
		GraceSeconds:       client.Seconds(0),
	})
	waitRunning(t, agent, started.ID)

	const requests = 8
	var group sync.WaitGroup
	times := make(chan time.Time, requests)
	for range requests {
		group.Go(func() {
			p, _, err := agent.Client.StopProcess(context.Background(), started.ID)
			switch {
			case err != nil:
				t.Errorf("a stop request: %v", err)
			case p.Stop == nil:
				t.Errorf("a stop request was answered without the stop on record: %+v", p)
			default:
				times <- p.Stop.RequestedAt
			}
		})
	}
	group.Wait()
	close(times)
	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, true)
	for at := range times {
		if !at.Equal(finished.Stop.RequestedAt) {
			t.Errorf("an answer names a stop request of %s, the finished process that of %s", at, finished.Stop.RequestedAt)
		}
	}
}
