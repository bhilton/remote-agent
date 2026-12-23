package acceptance

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/unix"
)

type cgroupChild struct {
	name, spawn, path string
}

func newCgroupChildren() []cgroupChild {
	return []cgroupChild{
		{name: "inherited", spawn: "spawn"},
		{name: "new_group", spawn: "spawn-group"},
		{name: "new_session", spawn: "spawn-session"},
	}
}

func (child cgroupChild) groupAndSession(pid, parentGroup, parentSession int) (group, session int) {
	switch child.name {
	case "new_group":
		return pid, parentSession
	case "new_session":
		return pid, pid
	default:
		return parentGroup, parentSession
	}
}

type cgroupTree struct {
	scenario      string
	parent        string
	exit, release *gate
	children      []cgroupChild
	request       client.StartRequest
}

// All three children share the same command, deadline and grace period.
// A separate gate lets retained children outlive the command.
func newCgroupTree(t *testing.T, a *Agent, scenario string) *cgroupTree {
	dir := t.TempDir()
	tree := &cgroupTree{
		scenario: scenario,
		parent:   filepath.Join(dir, "parent"),
		exit:     newGate(t),
		release:  newGate(t),
		children: newCgroupChildren(),
	}
	p := tree.parent
	argv := steps("mark:"+p+".runs", "handle:"+p+".asked", "ppid:"+p+".runner", "listen:"+p)
	for i := range tree.children {
		child := &tree.children[i]
		child.path = filepath.Join(dir, child.name)
		action := "handle"
		if scenario == "forced" || scenario == "deadline" || (scenario == "mixed" && child.name == "new_session") {
			action = "ignore"
		}
		path := child.path
		argv = append(argv, child.spawn+":"+action+":"+path+".asked|pid:"+path+".pid|listen:"+path+
			"|await:"+tree.release.path+"|mark:"+path+".done")
	}
	tree.request = client.StartRequest{
		ExpectedInstanceID: a.InstanceID,
		RequestID:          scenario,
		Argv:               append(argv, "await:"+tree.exit.path, "exit:4"),
		LeftoverChildren:   client.LeftoverKeep,
	}
	switch scenario {
	case "exit":
		tree.request.LeftoverChildren = ""
	case "forced":
		tree.request.GraceSeconds = client.Seconds(1)
	case "deadline":
		tree.request.TimeoutSeconds = 3
		tree.request.GraceSeconds = client.Seconds(1)
	case "mixed":
		tree.request.GraceSeconds = client.Seconds(2)
	case "zero_grace":
		tree.request.GraceSeconds = client.Seconds(0)
	}
	return tree
}

func (tree *cgroupTree) start(t *testing.T, a *Agent) *client.Process {
	p := startProcess(t, a, tree.request)
	if p.Cleanup != "" {
		t.Fatalf("unfinished process reports cleanup %q", p.Cleanup)
	}
	p = waitRunning(t, a, p.ID)
	if p.State != client.StateRunning || p.PID <= 0 || p.Cleanup != "" {
		t.Fatalf("expected running command without cleanup: %+v", p)
	}
	awaitFile(t, tree.parent)
	if group, err := unix.Getpgid(p.PID); err != nil || group != p.PID {
		t.Fatalf("command PID %d process group %d: %v", p.PID, group, err)
	}
	sid, err := unix.Getsid(p.PID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{p.PID: true}
	for _, child := range tree.children {
		// The listener is published after the handler and PID are ready.
		awaitFile(t, child.path)
		data, err := os.ReadFile(child.path + ".pid")
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(string(data))
		if err != nil || pid <= 0 || seen[pid] {
			t.Fatalf("%s reported invalid or duplicate PID %q", child.name, data)
		}
		seen[pid] = true
		group, session := child.groupAndSession(pid, p.PID, sid)
		if got, err := unix.Getpgid(pid); err != nil || got != group {
			t.Fatalf("%s PID %d process group %d, want %d: %v", child.name, pid, got, group, err)
		}
		if got, err := unix.Getsid(pid); err != nil || got != session {
			t.Fatalf("%s PID %d session %d, want %d: %v", child.name, pid, got, session, err)
		}
	}
	tree.requireLive(t)
	return p
}

func (tree *cgroupTree) requireLive(t *testing.T) {
	if !running(t, tree.parent) {
		t.Fatal("command no longer running")
	}
	tree.requireChildren(t)
}

func (tree *cgroupTree) requireChildren(t *testing.T) {
	for _, child := range tree.children {
		if !running(t, child.path) {
			t.Fatalf("%s child no longer running", child.name)
		}
	}
}

// Observe the handlers exiting while the ignoring child is still alive.
// During runner recovery these checks must not make any client requests.
func (tree *cgroupTree) awaitHoldout(t *testing.T) string {
	w := observe(caseContext(t), time.Now(), *helperLimit, 5*time.Second)
	defer w.cancel()
	for w.next() {
		var holdout string
		alone := exists(tree.parent+".asked") && !running(t, tree.parent)
		for _, child := range tree.children {
			if child.name == "new_session" {
				holdout = child.path
			} else if !exists(child.path+".asked") || running(t, child.path) {
				alone = false
			}
		}
		if alone && exists(holdout+".asked") && running(t, holdout) && !w.expired() {
			return holdout
		}
	}
	t.Fatalf("did not observe the new-session child alone during grace (%s)", w)
	return ""
}

func requireSignalMark(t *testing.T, path string, want bool) {
	t.Helper()
	if want {
		requireLocal(t, path+".asked", "run\n")
	} else if _, err := os.Stat(path + ".asked"); !os.IsNotExist(err) {
		t.Fatalf("unexpected stop marker for %s: %v", path, err)
	}
}

func (tree *cgroupTree) checkChildren(t *testing.T, signaled, released bool) {
	for _, child := range tree.children {
		t.Run(child.name, func(t *testing.T) {
			if running(t, child.path) {
				t.Error("child still alive")
			}
			requireSignalMark(t, child.path, signaled)
			if released {
				requireLocal(t, child.path+".done", "run\n")
			}
		})
	}
}
