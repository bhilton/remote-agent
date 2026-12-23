//go:build linux

package runner

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ownership "github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
)

func TestCgroupCleanupWithoutReadableEvents(t *testing.T) {
	// A failed exec can leave no descriptor available to read cgroup.events.
	// An empty directory models a leaf with no readable control files.
	g := &cgroup{path: t.TempDir(), log: io.Discard}
	var err error
	g.identity, err = os.Lstat(g.path)
	if err != nil {
		t.Fatal(err)
	}
	g.close()
	requireNoFile(t, g.path)
}

func TestCgroupCleanupOutsideHierarchy(t *testing.T) {
	g := &cgroup{path: t.TempDir(), log: io.Discard}
	nested := filepath.Join(g.path, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(filepath.Join(g.path, "cgroup.events"), "populated 0\n")
	// Neither an unknown identity nor a matching ordinary directory with
	// a plausible events file authorizes recursive removal.
	g.close()
	if _, err := os.Stat(nested); err != nil {
		t.Fatalf("unverified subtree removed: %v", err)
	}
	info, err := os.Lstat(g.path)
	if err != nil {
		t.Fatal(err)
	}
	g.identity = info
	g.close()
	if _, err := os.Stat(nested); err != nil {
		t.Fatalf("non-cgroup subtree removed: %v", err)
	}
}

func TestCgroupReplacement(t *testing.T) {
	original, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := &cgroup{path: t.TempDir(), identity: original, log: io.Discard}
	target := filepath.Join(g.path, "cgroup.kill")
	writeFile(target, "0")
	if err := g.kill(); err == nil || content(t, target) != "0" {
		t.Errorf("forced stop reached replacement: %v", err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	g.close()
	if _, err := os.Stat(g.path); err != nil {
		t.Fatalf("replacement removed: %v", err)
	}
}

func TestCgroupPopulation(t *testing.T) {
	var log bytes.Buffer
	g := &cgroup{path: t.TempDir(), log: &log}
	if !g.alive() || log.Len() == 0 {
		t.Error("unreadable population must be reported and treated as live")
	}
	var err error
	g.identity, err = os.Lstat(g.path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(g.path+"/cgroup.procs", "")
	for events, want := range map[string]int{"frozen 0\npopulated 0\n": 0, "populated 1\n": 1, "populated 00\n": 1, "frozen 0\n": 1} {
		writeFile(g.path+"/cgroup.events", events)
		if got := g.count(); got != want {
			t.Errorf("%q: counted %d, want %d", events, got, want)
		}
	}
	if err := os.Mkdir(g.path+"/nested", 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(g.path+"/cgroup.events", "populated 1\n")
	writeFile(g.path+"/cgroup.procs", "12\n12\n")
	writeFile(g.path+"/nested/cgroup.procs", "12\n13\n")
	if got := g.count(); got != 2 {
		t.Errorf("counted %d distinct members, want 2", got)
	}
}

const cgroupRunnerVar = "RUNNER_TEST_CGROUP"

func TestCgroupLaunchAuthority(t *testing.T) {
	for _, name := range []string{"runner.lock", "verdict.json"} {
		t.Run(name, func(t *testing.T) {
			marker := t.TempDir() + "/ran"
			dir := recorded(t, standIn("touch:"+marker))
			path := filepath.Join(string(dir), name)
			if name == "runner.lock" {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink("missing", path); err != nil {
				t.Fatal(err)
			}
			err := runInCgroup(dir, io.Discard)
			if name == "runner.lock" && err == nil {
				t.Error("runner accepted an unusable lock")
			}
			requireNoFile(t, filepath.Join(string(dir), "runner.ndjson"))
			requireNoFile(t, marker)
		})
	}
}

func init() {
	if os.Getenv(cgroupRunnerVar) == "1" {
		testRunner = runInCgroup
	}
}

// Run this test inside a delegated cgroup. Opting in makes missing
// delegation a test failure, so a misconfigured host cannot pass.
func TestCgroupDelegated(t *testing.T) {
	if os.Getenv("REMOTE_AGENT_CGROUP") != "1" {
		t.Skip("requires delegated cgroup v2")
	}
	t.Setenv(cgroupRunnerVar, "1")
	parent, err := runnerCgroup()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "command-"+testID)
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	t.Run("occupied", func(t *testing.T) {
		marker := t.TempDir() + "/ran"
		p, _ := ran(t, standIn("touch:"+marker))
		if p.Outcome != process.OutcomeStartFailed || p.Detail == "" || p.PID != 0 {
			t.Fatalf("unexpected result: %+v", p)
		}
		requireNoFile(t, marker)
	})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	t.Run("ownership collision", func(t *testing.T) {
		marker := t.TempDir() + "/ran"
		dir := recorded(t, standIn("touch:"+marker))
		root := filepath.Join(string(dir), "..", "..", "cgroups")
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		owner := filepath.Join(root, testID+".json")
		writeFile(owner, "previous owner")
		p := startRunner(t, dir).finish()
		if p.Outcome != process.OutcomeStartFailed || p.Detail == "" || content(t, owner) != "previous owner" {
			t.Fatalf("unexpected ownership collision result: %+v", p)
		}
		requireNoFile(t, marker)
		requireNoFile(t, path)
	})
	t.Run("exec failure", func(t *testing.T) {
		p, _ := ran(t, process.Request{Argv: []string{t.TempDir() + "/missing"}})
		if p.Outcome != process.OutcomeStartFailed || p.Detail == "" {
			t.Fatalf("unexpected result: %+v", p)
		}
		requireNoFile(t, path)
	})
	sibling, pid := startSibling(t)
	t.Run("stale PID", func(t *testing.T) {
		// A PID from an earlier snapshot can now belong to another command.
		// Its normal exit on release is checked by startSibling's cleanup.
		if err := ownership.TerminateMember(pid, path, nil); err != nil {
			t.Fatal(err)
		}
	})
	for _, name := range []string{"graceful", "forced", "zero grace", "deadline", "exit", "keep", "mixed"} {
		t.Run(name, func(t *testing.T) {
			exerciseCgroup(t, path, name)
			if !sibling.alive() {
				t.Fatal("sibling command ended")
			}
		})
	}
}

func startSibling(t *testing.T) (processTree, int) {
	scratch := t.TempDir()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), commandVar+"=touch:"+scratch+"/ready;await:"+scratch+"/release", "GORACE=atexit_sleep_ms=0")
	parent, err := runnerCgroup()
	if err != nil {
		t.Fatal(err)
	}
	path, err := os.MkdirTemp(parent, "sibling-")
	if err != nil {
		t.Fatal(err)
	}
	tree := &cgroup{path: path, log: io.Discard}
	if err := tree.start(cmd, nil); err != nil {
		tree.close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		writeFile(scratch+"/release", "")
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
		tree.close()
	})
	if !awaitFile(scratch+"/ready", testTimeout) {
		t.Fatal("sibling did not start")
	}
	return tree, cmd.Process.Pid
}

func TestProbeRequiresPositiveEvidence(t *testing.T) {
	g := &cgroup{path: t.TempDir()}
	// Member enumeration verifies the directory before reading cgroup.procs.
	var err error
	g.identity, err = os.Lstat(g.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.requirePopulated(); err == nil {
		t.Error("accepted missing events before signaling")
	}
	if err := waitProbeEmpty(t.Context(), g.populated); err == nil {
		t.Error("accepted missing events after kill")
	}
	writeFile(g.path+"/cgroup.events", "populated 0\n")
	if err := g.requirePopulated(); err == nil {
		t.Error("accepted empty group before signaling")
	}
	writeFile(g.path+"/cgroup.procs", "2000000000\n2000000001\n")
	if err := g.exercise(2000000000, strings.NewReader("R")); err == nil || !strings.Contains(err.Error(), "expected only") {
		t.Errorf("multiple members: %v", err)
	}
	for _, reply := range []string{"", "X"} {
		if err := acknowledgement(strings.NewReader(reply), 'T'); err == nil {
			t.Errorf("accepted %q as SIGTERM receipt", reply)
		}
	}
}

func TestProbeLifetime(t *testing.T) {
	var out bytes.Buffer
	if err := probeHelper(&out, time.Millisecond); err == nil || out.String() != "R" {
		t.Errorf("orphaned helper returned %v, replies %q", err, out.String())
	}
}
