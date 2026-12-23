package acceptance

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/unix"
)

type serviceTree struct {
	name            string
	mixed           bool
	s               *testService
	request         client.StartRequest
	id              string
	runner, command serviceProcess
	children        map[string]serviceProcess
}

// The service controls its workspace. Use atomic PID markers after handler
// installation and inspect /proc instead of dialing helper-supplied addresses.
func (s *testService) awaitPID(t *testing.T, name string) int {
	w := observe(caseContext(t), time.Now(), *helperLimit, time.Minute)
	defer w.cancel()
	for w.next() {
		data, err := serviceMarker(s.work, name+".pid")
		if os.IsNotExist(err) {
			continue
		}
		pid, parseErr := strconv.Atoi(data)
		if err != nil || parseErr != nil || pid <= 0 {
			t.Fatalf("%s PID marker %q: %v (%v)", name, data, err, parseErr)
		}
		if !w.expired() {
			return pid
		}
	}
	t.Fatalf("waiting for %s PID marker (%s)", name, w)
	return 0
}

func (s *testService) requireMark(t *testing.T, name string) {
	t.Helper()
	if data, err := serviceMarker(s.work, name); err != nil || data != "run\n" {
		t.Fatalf("expected one mark in %s, got %q: %v", name, data, err)
	}
}

func (s *testService) startCommand(t *testing.T, a *Agent, name string, mixed bool) *serviceTree {
	req := client.StartRequest{ExpectedInstanceID: a.InstanceID, RequestID: rand.Text(), Cwd: s.work}
	steps := []string{"handle:" + name + ".asked", "pid:" + name + ".pid"}
	if name == "parent" {
		steps = append(steps, "mark:runs", "line:before")
		for _, child := range newCgroupChildren() {
			action := "handle"
			if mixed && child.name == "new_session" {
				action = "ignore"
				req.GraceSeconds = client.Seconds(2)
			}
			steps = append(steps, child.spawn+":"+action+":"+child.name+".asked|pid:"+child.name+".pid|await:"+child.name+".hold")
		}
		steps = append(steps, "await:release", "line:after")
	}
	req.Argv = helperSteps(s.helper, *helperLimit, append(steps, "await:"+name+".hold")...)
	p := startProcess(t, a, req)
	running := waitRunning(t, a, p.ID)
	if running.State != client.StateRunning || running.PID <= 0 || running.PID != s.awaitPID(t, name) || running.RequestID != req.RequestID {
		t.Fatalf("expected running %s, got %+v", name, running)
	}
	command := s.process(t, running.PID, "/command-"+p.ID)
	runner := s.process(t, command.parent, "")
	if command.group != command.pid || command.session != runner.session {
		t.Fatalf("unexpected command %+v under runner %+v", command, runner)
	}
	tree := &serviceTree{s: s, name: name, mixed: mixed, request: req, id: p.ID, runner: runner, command: command}
	if name == "parent" {
		tree.children = make(map[string]serviceProcess)
		for _, child := range newCgroupChildren() {
			pid := s.awaitPID(t, child.name)
			got := s.process(t, pid, "/command-"+p.ID)
			group, session := child.groupAndSession(pid, command.group, command.session)
			if got.parent != command.pid || got.group != group || got.session != session {
				t.Fatalf("unexpected %s %+v under %+v", child.name, got, command)
			}
			tree.children[child.name] = got
		}
	}
	return tree
}

func (tree *serviceTree) checkProcess(t *testing.T, want serviceProcess, subgroup string, reparent bool) {
	t.Helper()
	got := tree.s.process(t, want.pid, subgroup)
	// A detached runner can lose its agent. The last child loses the
	// command when the command handles SIGTERM.
	if reparent {
		want.parent = got.parent
	}
	if got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
}

func (tree *serviceTree) requireLive(t *testing.T) {
	tree.checkProcess(t, tree.runner, "", true)
	tree.checkProcess(t, tree.command, "/command-"+tree.id, false)
	for _, child := range tree.children {
		tree.checkProcess(t, child, "/command-"+tree.id, false)
	}
}

// Reaping an exiting handler between opening /proc/<pid>/stat and reading
// it can return ESRCH. A process expected to survive must still be readable.
func handlerGone(err error) bool {
	return errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ESRCH)
}

func TestServiceHandlerGone(t *testing.T) {
	covers(t, "PROC-5", "ADR 0048")
	for errno, want := range map[unix.Errno]bool{unix.ENOENT: true, unix.ESRCH: true, unix.EACCES: false, unix.EIO: false} {
		err := &os.PathError{Op: "read", Path: "/proc/42/stat", Err: errno}
		if handlerGone(err) != want {
			t.Errorf("handlerGone(%v) should be %t", err, want)
		}
	}
}

func (tree *serviceTree) awaitHoldout(t *testing.T) {
	w := observe(caseContext(t), time.Now(), *helperLimit, 5*time.Second)
	defer w.cancel()
	for w.next() {
		alone := true
		for _, p := range []serviceProcess{tree.command, tree.children["inherited"], tree.children["new_group"]} {
			got, err := serviceStat(p.pid)
			if handlerGone(err) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			// A zombie or recycled PID cannot be a live handler.
			if !got.dead && got.start == p.start {
				alone = false
			}
		}
		if alone {
			data, err := serviceMarker(tree.s.work, "new_session.asked")
			if os.IsNotExist(err) || (err == nil && data == "") {
				continue
			}
			if err != nil || data != "run\n" {
				t.Fatalf("holdout signal marker %q: %v", data, err)
			}
			tree.checkProcess(t, tree.children["new_session"], "/command-"+tree.id, true)
			if !w.expired() {
				return
			}
		}
	}
	t.Fatalf("did not observe new-session child alone during grace (%s)", w)
}

// The ignoring child could survive an earlier signal from replacement
// or the sibling stop. Its marker must be attributable to this stop.
func (tree *serviceTree) checkUnsignaled() error {
	names := []string{tree.name}
	for child := range tree.children {
		names = append(names, child)
	}
	for _, name := range names {
		_, err := serviceMarker(tree.s.work, name+".asked")
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("%s already signaled before stop", name)
	}
	return nil
}

func TestServiceStaleSignal(t *testing.T) {
	covers(t, "PROC-5", "ADR 0048")
	work := t.TempDir()
	tree := serviceTree{s: &testService{work: work}, name: "parent", children: map[string]serviceProcess{"new_session": {}}}
	if err := tree.checkUnsignaled(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "new_session.asked"), []byte("run\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if tree.checkUnsignaled() == nil {
		t.Fatal("accepted an earlier signal to the ignoring child")
	}
}

func (tree *serviceTree) stop(t *testing.T, a *Agent) {
	if err := tree.checkUnsignaled(); err != nil {
		t.Fatal(err)
	}
	stopProcess(t, a, tree.id)
	if tree.mixed {
		tree.awaitHoldout(t)
	}
	p := waitFinished(t, a, tree.id)
	if p.Cleanup != client.CleanupConfirmed && p.Cleanup != client.CleanupUnconfirmed {
		t.Errorf("wait returned unexpected cleanup %q", p.Cleanup)
	}
	requireStopped(t, p, client.OutcomeStopped, client.StopReasonClient, tree.mixed)
	if p.ExitCode == nil || *p.ExitCode != exitStopped {
		t.Errorf("exit code %s, want %d", describeExitCode(p.ExitCode), exitStopped)
	}
	tree.s.requireMark(t, tree.name+".asked")
	for child := range tree.children {
		tree.s.requireMark(t, child+".asked")
	}
	awaitConfirmed(t, a, tree.id)
	requireCleanupReady(t, a, true)
}
