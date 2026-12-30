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
			dir := recoveryHistory(t, LeftoverKeep, tc.events)
			// Even a late stop request cannot revoke ordinary exit.
			if err := dir.RequestStop(now); err != nil {
				t.Fatal(err)
			}
			if err := dir.WriteVerdict(Verdict{Time: now, Outcome: OutcomeExited}); err != nil {
				t.Fatal(err)
			}
			if got := releasedChildren(dir); got != tc.released {
				t.Fatalf("released = %v, want %v", got, tc.released)
			}
			if err := os.WriteFile(dir.runnerFile(), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if releasedChildren(dir) {
				t.Fatal("released from a verdict alone")
			}
		})
	}
}

func TestReleaseRequiresUnambiguousExit(t *testing.T) {
	now := time.Now()
	dir := recoveryHistory(t, LeftoverKeep, nil)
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
		if got := releasedChildren(dir); got != tc.release {
			t.Errorf("with %s, released = %v, want %v", tc.field, got, tc.release)
		}
	}
}

func TestRecovery(t *testing.T) {
	now := time.Now()
	start, stop, killed := Started(now, 1, 2), Stopping(now, StopClient), Killed(now)
	exit := Exited(now, 0)
	leftovers := exit
	leftovers.LeftoverStopped = 2
	noCode := exit
	noCode.ExitCode = nil
	for _, tc := range []struct {
		name   string
		policy string
		events []Event
		want   string
	}{
		{"before start", LeftoverKeep, nil, "terminate"},
		{"started", LeftoverKeep, []Event{start}, "terminate"},
		{"stopping", LeftoverKeep, []Event{start, stop}, "terminate"},
		{"escalated", LeftoverKeep, []Event{start, stop, killed}, "force"},
		{"failed kill", LeftoverKeep, []Event{killed, Stopped(now, StopClient, nil)}, "force"},
		{"leftovers", LeftoverStop, []Event{start, killed, leftovers}, "force"},
		{"exited", LeftoverStop, []Event{exit}, "terminate"},
		{"keep", LeftoverKeep, []Event{exit}, "release"},
		{"start failed", LeftoverStop, []Event{StartFailed(now, "failed")}, "defer"},
		{"missing code", LeftoverKeep, []Event{noCode}, "defer"},
		{"bad order", LeftoverStop, []Event{killed, start}, "defer"},
		{"duplicate", LeftoverKeep, []Event{start, start}, "defer"},
		{"two outcomes", LeftoverKeep, []Event{exit, exit}, "defer"},
		{"kept but killed", LeftoverKeep, []Event{killed, exit}, "defer"},
		{"conflicting reason", LeftoverKeep, []Event{stop, Stopped(now, StopTimeout, nil)}, "defer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := recoveryHistory(t, tc.policy, tc.events)
			keep := tc.policy == LeftoverKeep
			const grace = DefaultGraceSeconds * time.Second
			release, force, err := dir.Recovery(keep, grace)
			got := "terminate"
			switch {
			case err != nil:
				got = "defer"
			case release:
				got = "release"
			case force:
				got = "force"
			}
			if got != tc.want {
				t.Fatalf("got %s (%v), want %s", got, err, tc.want)
			}
		})
	}
}

func TestRecoveryRequiresEvidence(t *testing.T) {
	dir := recoveryHistory(t, LeftoverStop, nil)
	const grace = DefaultGraceSeconds * time.Second
	if _, _, err := dir.Recovery(true, grace); err == nil {
		t.Fatal("accepted lost keep setting")
	}
	if _, _, err := dir.Recovery(false, 0); err == nil {
		t.Fatal("accepted changed grace")
	}
	if err := dir.WriteVerdict(Verdict{Time: time.Now(), Outcome: OutcomeInterrupted, Reason: InterruptRunnerLost}); err != nil {
		t.Fatal(err)
	}
	if release, force, err := dir.Recovery(false, grace); err != nil || release || force {
		t.Fatalf("lost runner: %v, %v, %v", release, force, err)
	}
	if err := os.Remove(dir.runnerFile()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dir.Recovery(false, grace); err == nil {
		t.Fatal("accepted missing journal")
	}
	for _, bad := range []string{"{\n", "\n", `{"format":2,"event":"killed","time":"2026-12-01T00:00:00Z"}`} {
		if err := os.WriteFile(dir.runnerFile(), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := dir.Recovery(false, grace); err == nil {
			t.Fatal("accepted damaged journal")
		}
	}
}

func recoveryHistory(t *testing.T, policy string, events []Event) Dir {
	t.Helper()
	now := time.Now()
	request := &Request{Argv: []string{"prog"}, LeftoverChildren: policy}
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
	for _, e := range events {
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func releasedChildren(dir Dir) bool {
	release, _, err := dir.Recovery(true, DefaultGraceSeconds*time.Second)
	return err == nil && release
}

func TestRecoveryRejectsReplacedJournal(t *testing.T) {
	dir := recoveryHistory(t, LeftoverKeep, []Event{Exited(time.Now(), 0)})
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir.runnerFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(empty, dir.runnerFile()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dir.Recovery(true, DefaultGraceSeconds*time.Second); err == nil {
		t.Fatal("symlink mistaken for empty journal")
	}
}

func TestRecoveryAfterJournalWriteError(t *testing.T) {
	line := journalLine(t, journalStart())
	for _, policy := range []string{LeftoverStop, LeftoverKeep} {
		t.Run(policy, func(t *testing.T) {
			keep := policy == LeftoverKeep
			for _, cut := range []int{0, 14, len(line) - 1, len(line)} {
				_, dir := created(t, Request{Argv: []string{"prog"}, LeftoverChildren: policy})
				j := startWithShortWrite(t, dir, cut)
				if err := j.Append(Exited(finishedAt, 6)); err != nil {
					t.Fatal(err)
				}
				if p := load(t, dir); p.Outcome != OutcomeExited {
					t.Fatalf("cut %d: lost exit: %+v", cut, p)
				}
				release, killed, err := dir.Recovery(keep, DefaultGraceSeconds*time.Second)
				damaged := cut > 0 && cut < len(line)
				if (err != nil) != damaged || release != (keep && !damaged) || killed {
					t.Errorf("cut %d: recovery = %v, %v, %v", cut, release, killed, err)
				}
			}
		})
	}
}
