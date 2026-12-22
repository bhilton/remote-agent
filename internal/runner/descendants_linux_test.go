//go:build linux

package runner

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ownership "github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/testproc"
	"golang.org/x/sys/unix"
)

type descendant struct {
	name, spawn, marker, group string
	pid                        int
}

func exerciseCgroup(t *testing.T, path, name string) {
	scratch := t.TempDir()
	children := []descendant{
		{name: "inherited", spawn: "spawn", group: path},
		{name: "new group", spawn: "spawn-group", group: path},
		{name: "new session", spawn: "spawn-session", group: path + "/nested"},
	}
	steps := "handle:" + scratch + "/parent;pid:" + scratch + "/pid"
	for i := range children {
		child := &children[i]
		child.marker = scratch + "/" + child.spawn
		action := "handle"
		if name == "forced" || name == "deadline" || (name == "mixed" && child.spawn == "spawn-session") {
			action = "ignore"
		}
		// Publish the PID only after the signal handler is installed.
		steps += ";" + child.spawn + ":" + action + ":" + child.marker + "|pid:" + child.marker + ".pid" +
			"|await:" + scratch + "/release|touch:" + child.marker + ".released"
	}
	request := standIn(steps + ";await:" + scratch + "/exit;exit:7")
	request.GraceSeconds = seconds(1)
	switch name {
	case "zero grace":
		request.GraceSeconds = seconds(0)
	case "deadline":
		request.TimeoutSeconds = 3
	case "mixed":
		request.GraceSeconds = seconds(2)
	}
	if name != "exit" {
		request.LeftoverChildren = process.LeftoverKeep
	}
	var retained os.FileInfo
	// Wait after the runner's cleanup so the release gate stays visible
	// until even retained children have had a chance to read it.
	t.Cleanup(func() {
		if t.Failed() {
			for _, child := range children {
				if child.pid > 0 && !testproc.WaitGone(child.pid, time.Second) {
					t.Errorf("%s (PID %d) still running after release", child.name, child.pid)
				}
			}
		}
		// A failed retention assertion must not leave the shared command
		// path occupied for the next scenario.
		if retained != nil {
			if err := ownership.RemoveEmpty(path, retained); err != nil {
				t.Error(err)
			}
			requireNoFile(t, path)
		}
	})
	r := startRunner(t, recorded(t, request))
	// The runner may already have exited with retained children. Release
	// them on failure without signalling a PID that could have been reused.
	t.Cleanup(func() {
		if t.Failed() {
			writeFile(scratch+"/release", "")
		}
	})
	r.await(scratch + "/pid")
	parent := r.pidIn(scratch + "/pid")
	session := prepareDescendants(t, r, path, parent, children)
	if name == "keep" {
		var err error
		retained, err = os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	switch name {
	case "exit", "keep":
		writeFile(scratch+"/exit", "")
	case "deadline":
		// Only the runner's deadline should trigger this stop.
	default:
		r.stopNow()
		if name == "mixed" {
			requireHoldout(t, path, session)
		}
	}
	p := r.finish()
	if p.PID != parent {
		t.Errorf("recorded PID %d, want %d", p.PID, parent)
	}
	checkCommand(t, p, name, scratch+"/parent", len(children))
	requireGone(t, "command", parent)
	if name == "keep" {
		for _, child := range children {
			requireMembership(t, child.pid, child.group)
		}
		writeFile(scratch+"/release", "")
	}
	for _, child := range children {
		// Filtering subtests with -run must not race RemoveEmpty against
		// the exit of an unselected child.
		requireGone(t, child.name, child.pid)
		t.Run(child.name, func(t *testing.T) {
			requireTerminationSignal(t, child.marker, name != "keep" && name != "zero grace")
			if name == "keep" && !r.exists(child.marker+".released") {
				t.Error("retained child did not acknowledge release")
			}
		})
	}
	if name != "keep" {
		requireNoFile(t, path)
	}
}

func prepareDescendants(t *testing.T, r *runnerUnderTest, path string, parent int, children []descendant) descendant {
	if parent <= 0 {
		t.Fatalf("invalid command PID %d", parent)
	}
	sid, err := unix.Getsid(parent)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupAndSession(t, parent, parent, sid)
	requireMembership(t, parent, path)
	requireMembership(t, r.cmd.Process.Pid, filepath.Dir(path))
	if !r.exists(filepath.Join(string(r.dir), "cgroup.pending")) {
		t.Fatal("command executed without pending ownership")
	}
	seen := map[int]bool{parent: true}
	var session descendant
	for i := range children {
		child := &children[i]
		r.await(child.marker + ".pid")
		child.pid = r.pidIn(child.marker + ".pid")
		if child.pid <= 0 || seen[child.pid] {
			t.Fatalf("%s reported invalid or duplicate PID %d", child.name, child.pid)
		}
		seen[child.pid] = true
		requireMembership(t, child.pid, path)
		switch child.spawn {
		case "spawn":
			requireGroupAndSession(t, child.pid, parent, sid)
		case "spawn-group":
			requireGroupAndSession(t, child.pid, child.pid, sid)
		case "spawn-session":
			requireGroupAndSession(t, child.pid, child.pid, child.pid)
			session = *child
		}
	}
	// One nested member exercises recursive signalling and bottom-up cleanup.
	if err := os.Mkdir(session.group, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(session.group+"/cgroup.procs", []byte(strconv.Itoa(session.pid)), 0600); err != nil {
		t.Fatal(err)
	}
	requireMembership(t, session.pid, session.group)
	return session
}

func requireMembership(t *testing.T, pid int, path string) {
	t.Helper()
	if group, err := ownership.ProcessPath(pid); err != nil || group != path {
		t.Fatalf("PID %d in %q, want %q: %v", pid, group, path, err)
	}
}

func requireGroupAndSession(t *testing.T, pid, pgid, sid int) {
	t.Helper()
	if got, err := unix.Getpgid(pid); err != nil || got != pgid {
		t.Fatalf("PID %d process group %d, want %d: %v", pid, got, pgid, err)
	}
	if got, err := unix.Getsid(pid); err != nil || got != sid {
		t.Fatalf("PID %d session %d, want %d: %v", pid, got, sid, err)
	}
}

func requireHoldout(t *testing.T, path string, child descendant) {
	// cgroup.procs excludes zombies, so this observation during grace
	// does not depend on how quickly the host reaps orphaned children.
	for deadline := time.Now().Add(testTimeout); time.Now().Before(deadline); {
		if content(t, path+"/cgroup.procs") == "" && awaitFile(child.marker, treePollInterval) {
			requireTerminationSignal(t, child.marker, true)
			if got := strings.TrimSpace(content(t, child.group+"/cgroup.procs")); got != strconv.Itoa(child.pid) {
				t.Fatalf("nested members %q, want holdout %d", got, child.pid)
			}
			return
		}
		time.Sleep(treePollInterval)
	}
	t.Fatal("did not observe the session child alone during grace")
}

func requireTerminationSignal(t *testing.T, marker string, want bool) {
	t.Helper()
	if !want {
		requireNoFile(t, marker)
	} else if got := content(t, marker); got != unix.SIGTERM.String() {
		t.Errorf("%s received %q, want SIGTERM", filepath.Base(marker), got)
	}
}

func checkCommand(t *testing.T, p *process.Process, name, marker string, count int) {
	requireTerminationSignal(t, marker, name != "zero grace" && name != "exit" && name != "keep")
	switch name {
	case "exit", "keep":
		requireExited(t, p, 7)
		if name == "keep" {
			count = 0
		}
		if p.Stop != nil || p.LeftoverStopped != count {
			t.Errorf("stop %+v, stopped %d leftovers, want no stop and %d leftovers stopped", p.Stop, p.LeftoverStopped, count)
		}
		return
	case "deadline":
		requireStopped(t, p, process.OutcomeTimedOut, process.StopTimeout, true)
	default:
		requireStopped(t, p, process.OutcomeStopped, process.StopClient, name != "graceful")
	}
	if name == "zero grace" {
		if p.ExitCode != nil {
			t.Errorf("killed command reported exit code %d", *p.ExitCode)
		}
	} else if p.ExitCode == nil || *p.ExitCode != handledExit {
		t.Errorf("command exit code %s, want %d", describe(p.ExitCode), handledExit)
	}
}
