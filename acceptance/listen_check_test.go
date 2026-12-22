package acceptance

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A restarted agent can inherit the PID in the file left by its predecessor.
// Hold the old file through the first poll without relying on OS PID reuse.
func TestListenFileWithReusedPID(t *testing.T) {
	covers(t, "QA-1", "REL-4", "ADR 0022")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent", "listen.json")
	pid := os.Getpid()
	previous := ListenFile{Address: "127.0.0.1:12345", PID: pid, StartedAt: time.Unix(10, 0).UTC()}
	next := previous
	next.Address = "127.0.0.1:12346"
	publish := func(l ListenFile) error {
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o600)
	}
	if err := publish(previous); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		a := &Agent{t: t, StateDir: dir, cmd: &exec.Cmd{Process: &os.Process{Pid: pid}}, stderr: &lockedBuffer{}}
		wrong := next
		wrong.PID++
		go func() {
			time.Sleep(pollInterval / 2)
			if err := publish(wrong); err != nil {
				t.Error(err)
			}
			time.Sleep(pollInterval)
			if err := publish(next); err != nil {
				t.Error(err)
			}
		}()
		if got := a.waitForListenFile(t.Context(), previous); got != next {
			t.Fatalf("selected %+v, want replacement %+v", got, next)
		}
	})
}

func TestListenFileReplacement(t *testing.T) {
	covers(t, "QA-1", "REL-4", "ADR 0022")
	start := time.Unix(10, 0).UTC()
	const addr = "127.0.0.1:12345"
	old := ListenFile{addr, 42, start}
	for _, tc := range []struct {
		name           string
		previous, next ListenFile
		want           bool
	}{
		{"first", ListenFile{}, old, true},
		{"unchanged", old, old, false},
		{"same instant", old, ListenFile{addr, 42, start.In(time.FixedZone("other", 3600))}, false},
		{"PID", old, ListenFile{addr, 43, start}, true},
		{"address", old, ListenFile{"127.0.0.1:12346", 42, start}, true},
		{"later", old, ListenFile{addr, 42, start.Add(time.Second)}, true},
		{"earlier", old, ListenFile{addr, 42, start.Add(-time.Second)}, true},
		{"zero PID", old, ListenFile{addr, 0, start.Add(time.Second)}, false},
		{"negative PID", old, ListenFile{addr, -1, start.Add(time.Second)}, false},
	} {
		if got := tc.next.replaces(tc.previous); got != tc.want {
			t.Errorf("%s: replaces = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestListenFileAPIMismatch(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	a := startAgent(t)
	actual := a.Listen.StartedAt
	a.Listen.StartedAt = actual.Add(-time.Second)
	if err := a.waitForAPI(); err == nil {
		t.Fatal("accepted a response with a different start time")
	} else if !strings.Contains(err.Error(), actual.String()) || !strings.Contains(err.Error(), a.Listen.StartedAt.String()) {
		t.Fatalf("expected both start times in mismatch: %v", err)
	}
}
