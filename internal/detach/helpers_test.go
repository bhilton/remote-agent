package detach

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/testproc"
)

// agentUnderTest is one agent stand-in and the processes it started.
type agentUnderTest struct {
	t      *testing.T
	dir    string
	cmd    *exec.Cmd
	exited chan struct{}
	report agentReport
}

// startAgentStandIn starts an agent stand-in. prepare may change how the
// agent process itself is created. The caller waits for the report with
// awaitReport. Every process of the stand-in is killed when the test ends.
func startAgentStandIn(t *testing.T, prepare func(*exec.Cmd), options ...string) *agentUnderTest {
	t.Helper()
	a := &agentUnderTest{t: t, dir: t.TempDir(), exited: make(chan struct{})}
	a.cmd = standInCommand("agent", a.dir, options...)
	stderr, err := os.Create(filepath.Join(a.dir, "agent.stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	a.cmd.Stderr = stderr
	if prepare != nil {
		prepare(a.cmd)
	}
	if err := a.cmd.Start(); err != nil {
		t.Fatalf("starting the agent stand-in: %v", err)
	}
	go func() {
		_ = a.cmd.Wait()
		close(a.exited)
	}()
	t.Cleanup(a.cleanup)
	return a
}

// awaitReport waits until the agent has started its children and they run.
func (a *agentUnderTest) awaitReport() agentReport {
	a.t.Helper()
	for _, marker := range []string{"agent.json", "plain.started", "runner.started"} {
		a.await(marker)
	}
	a.readJSON("agent.json", &a.report)
	a.t.Logf("agent %d started plain child %d and runner %d (in a job: %v); the runner describes itself as %s",
		a.report.PID, a.report.PlainPID, a.report.RunnerPID, a.report.InJob, a.read("runner.started"))
	return a.report
}

// cleanup kills whatever is left, so that the temporary directory can be
// removed: on Windows a file that a running process holds open cannot be.
func (a *agentUnderTest) cleanup() {
	_ = a.cmd.Process.Kill()
	<-a.exited
	for _, pid := range []int{a.report.PlainPID, a.report.RunnerPID} {
		if pid == 0 {
			continue
		}
		if process, err := os.FindProcess(pid); err == nil {
			_ = process.Kill()
		}
		testproc.WaitGone(pid, markerTimeout)
	}
	if a.t.Failed() {
		a.t.Logf("agent stderr: %q; runner stderr: %q", a.read("agent.stderr"), a.read("runner.stderr"))
	}
}

// await fails the test when the marker does not appear.
func (a *agentUnderTest) await(marker string) {
	a.t.Helper()
	if !waitForMarker(a.dir, marker, markerTimeout) {
		a.t.Fatalf("the marker %s did not appear within %s", marker, markerTimeout)
	}
}

func (a *agentUnderTest) has(marker string) bool {
	_, err := os.Stat(filepath.Join(a.dir, marker))
	return err == nil
}

func (a *agentUnderTest) mark(marker string) {
	a.t.Helper()
	if err := writeMarker(a.dir, marker, ""); err != nil {
		a.t.Fatal(err)
	}
}

// read returns the content of a file in the stand-in's directory, or the
// empty string when there is none.
func (a *agentUnderTest) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(a.dir, name))
	return string(data)
}

func (a *agentUnderTest) readJSON(name string, into any) {
	a.t.Helper()
	if err := json.Unmarshal([]byte(a.read(name)), into); err != nil {
		a.t.Fatalf("%s holds %q: %v", name, a.read(name), err)
	}
}

// waitExited fails the test when the agent stand-in itself is still running
// after the timeout.
func (a *agentUnderTest) waitExited() {
	a.t.Helper()
	select {
	case <-a.exited:
	case <-time.After(markerTimeout):
		a.t.Fatalf("the agent stand-in was still running after %s", markerTimeout)
	}
}

// releaseRunner lets the runner do its work and returns what it recorded.
// A runner that was harmed by what the test did to the agent never gets
// there.
func (a *agentUnderTest) releaseRunner() map[string]any {
	a.t.Helper()
	a.mark("release")
	a.await("runner.finished")
	var result map[string]any
	a.readJSON("runner.finished", &result)
	a.t.Logf("the runner finished its work: %s", a.read("runner.finished"))
	return result
}

// requireGone fails the test when the process is still running after the
// timeout.
func requireGone(t *testing.T, what string, pid int) {
	t.Helper()
	if !testproc.WaitGone(pid, markerTimeout) {
		t.Fatalf("%s (process %d) was still running after %s", what, pid, markerTimeout)
	}
}

// requirePortFree fails the test when the port the dead agent listened on
// cannot be bound again. It could not be while any process still held the
// agent's socket, which is what a runner that inherited it would do.
func requirePortFree(t *testing.T, port int) {
	t.Helper()
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("the agent's port %d cannot be bound after the agent is gone: %v", port, err)
	}
	_ = listener.Close()
}
