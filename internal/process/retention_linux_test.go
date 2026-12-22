package process

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReleasedChildren(t *testing.T) {
	now := time.Now()
	start := Started(now, 1, 2)
	exit := Exited(now, 4)
	noCode := exit
	noCode.ExitCode = nil
	for _, tc := range []struct {
		name     string
		events   []Event
		released bool
	}{
		{"ordinary", []Event{start, exit}, true},
		{"missing start", []Event{exit}, true},
		{"missing code", []Event{noCode}, false},
		{"lost runner", []Event{start}, false},
		{"stop", []Event{start, Stopped(now, StopClient, nil)}, false},
		{"contradiction", []Event{Stopping(now, StopTimeout), exit}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &Request{Argv: []string{"prog"}, LeftoverChildren: LeftoverKeep}
			if err := request.Normalize(); err != nil {
				t.Fatal(err)
			}
			var ids IDs
			dir, err := NewStore(filepath.Join(t.TempDir(), "processes")).Create(ids.Next(now), request, now, "")
			if err != nil {
				t.Fatal(err)
			}
			j, err := OpenJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range tc.events {
				if err := j.Append(e); err != nil {
					t.Fatal(err)
				}
			}
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			// Even a late stop request cannot revoke ordinary exit.
			if err := dir.RequestStop(now); err != nil {
				t.Fatal(err)
			}
			if err := dir.WriteVerdict(Verdict{Time: now, Outcome: OutcomeExited}); err != nil {
				t.Fatal(err)
			}
			if got := dir.ReleasedChildren(); got != tc.released {
				t.Fatalf("released = %v, want %v", got, tc.released)
			}
			if err := os.WriteFile(dir.runnerFile(), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if dir.ReleasedChildren() {
				t.Fatal("released from a verdict alone")
			}
		})
	}
}

func TestReleaseRequiresUnambiguousExit(t *testing.T) {
	request := &Request{Argv: []string{"prog"}, LeftoverChildren: LeftoverKeep}
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var ids IDs
	dir, err := NewStore(filepath.Join(t.TempDir(), "processes")).Create(ids.Next(now), request, now, "")
	if err != nil {
		t.Fatal(err)
	}
	exit, err := json.Marshal(Exited(now, 4))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		field   string
		release bool
	}{
		{`"Outcome":"stopped"`, false},
		{`"Event":"stopping"`, false},
		{`"Format":0`, false},
		{`"EXIT_CODE":null`, false},
		{`"reason":"client"`, false},
		{`"leftover_children_stopped":1`, false},
		{`"future":true`, true},
	} {
		line := string(exit[:len(exit)-1]) + "," + tc.field + "}\n"
		if err := os.WriteFile(dir.runnerFile(), []byte(line), 0600); err != nil {
			t.Fatal(err)
		}
		if got := dir.ReleasedChildren(); got != tc.release {
			t.Errorf("with %s, released = %v, want %v", tc.field, got, tc.release)
		}
	}
}
