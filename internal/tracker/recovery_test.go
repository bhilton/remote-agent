package tracker

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// Publish records directly so several processes can claim the same request ID.
func retained(t *testing.T, root, requestID, program string) string {
	t.Helper()
	r := &process.Request{RequestID: requestID, Argv: []string{program}}
	if err := r.Normalize(); err != nil {
		t.Fatal(err)
	}
	var ids process.IDs
	id := ids.Next(time.Now())
	if _, err := process.NewStore(root).Create(id, r, now(), ""); err != nil {
		t.Fatal(err)
	}
	return id
}

func recovering(t *testing.T, root string) *fixture {
	return fixtureWith(t, root, func(o *Options) {
		o.MaxAge = time.Hour
		o.RunnerCommand = func(process.Dir) *exec.Cmd {
			t.Error("unexpected launch")
			return exec.Command(filepath.Join(root, "absent"))
		}
	})
}

func TestIncompleteRecovery(t *testing.T) {
	for _, kind := range []string{"malformed", "unsupported", "missing ID", "read failure"} {
		t.Run(kind, func(t *testing.T) {
			root := storeRoot(t)
			id := retained(t, root, "private-id", "private-command")
			path := filepath.Join(root, id, "request.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "read failure":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				damage(t, root, id)
			case "unsupported":
				writeRecoveryFile(t, path, `{"format":999,"id":"`+id+`","request_id":"private-id"}`)
			case "missing ID":
				writeRecoveryFile(t, path, `{"format":2,"id":"`+id+`"}`)
			}
			f := recovering(t, root)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			writeRecoveryFile(t, path, string(data))
			if _, err := f.Get(id); err != nil {
				t.Fatal(err)
			}
			if log := f.log.String(); !reportedUnreadable(log, id) || strings.Contains(log, "private-") || !strings.Contains(log, "restart") {
				t.Errorf("startup log %s", log)
			}
			if err := f.Delete(id); !errors.Is(err, ErrProcessRecordUnresolved) {
				t.Errorf("delete: %v", err)
			}
			f.RemoveExpired(time.Now().Add(2 * time.Hour))
			if _, err := f.Get(id); err != nil {
				t.Error(err)
			}
			if _, created, err := f.Start(&process.Request{RequestID: "private-id", Argv: []string{"private-command"}}); created || !errors.Is(err, ErrRequestIndexIncomplete) {
				t.Errorf("created %v, error %v", created, err)
			}
		})
	}
}

func writeRecoveryFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateRecovery(t *testing.T) {
	for _, kind := range []string{"same", "different", "partial", "third"} {
		t.Run(kind, func(t *testing.T) {
			root := storeRoot(t)
			ids := []string{retained(t, root, "private-id", "private-command")}
			other := "private-command"
			if kind == "different" {
				other = "different"
			}
			ids = append(ids, retained(t, root, "private-id", other))
			if kind == "third" {
				ids = append(ids, retained(t, root, "private-id", other))
			}
			if kind == "partial" {
				writeRecoveryFile(t, filepath.Join(root, ids[1], "request.json"), `{"format":2,"id":"`+ids[1]+`","request_id":"private-id"}`)
			}
			known := retained(t, root, "known", "prog")
			expire := retained(t, root, "expire", "prog")
			f := recovering(t, root)
			log := f.log.String()
			if strings.Contains(log, "private-") || !strings.Contains(log, "duplicate") {
				t.Errorf("startup log %s", log)
			}
			checkConcurrentRecovery(t, f, known)
			if entries, err := os.ReadDir(root); err != nil || len(entries) != len(ids)+2 {
				t.Fatalf("directories %v (%v)", entries, err)
			}
			if err := f.Delete(known); err != nil {
				t.Fatal(err)
			}
			f.RemoveExpired(time.Now().Add(2 * time.Hour))
			if _, err := f.Get(expire); !errors.Is(err, process.ErrNotFound) {
				t.Errorf("expired: %v", err)
			}
			if len(f.byRequestID) != 0 {
				t.Errorf("retained mappings %v", f.byRequestID)
			}
			for _, id := range ids {
				if !strings.Contains(log, id) {
					t.Errorf("missing %s in %s", id, log)
				}
				if _, err := os.Stat(filepath.Join(root, id)); err != nil {
					t.Error(err)
				}
				if err := f.Delete(id); !errors.Is(err, ErrProcessRecordUnresolved) {
					t.Errorf("delete %s: %v", id, err)
				}
			}
		})
	}
}

func checkConcurrentRecovery(t *testing.T, f *fixture, known string) {
	t.Helper()
	var group sync.WaitGroup
	for _, tc := range []struct {
		id, program string
		want        error
	}{
		{"known", "prog", nil},
		{"known", "other", ErrRequestIDReused},
		{"private-id", "private-command", ErrRequestIndexIncomplete},
		{"fresh", "prog", ErrRequestIndexIncomplete},
		{"", "prog", ErrRequestIndexIncomplete},
	} {
		group.Go(func() {
			p, created, err := f.Start(&process.Request{RequestID: tc.id, Argv: []string{tc.program}})
			if created || !errors.Is(err, tc.want) || (tc.want == nil && (p == nil || p.ID != known)) {
				t.Errorf("%+v: got %+v, created %v, error %v", tc, p, created, err)
			}
		})
	}
	group.Wait()
}

func TestRecoveryDiagnosticsAtErrorLevel(t *testing.T) {
	root := storeRoot(t)
	broken := retained(t, root, "broken", "prog")
	damage(t, root, broken)
	first := retained(t, root, "duplicate-id", "prog")
	second := retained(t, root, "duplicate-id", "prog")

	var log strings.Builder
	fixtureWith(t, root, func(o *Options) {
		o.Log = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelError}))
	})
	for _, detail := range []string{broken, "invalid request record", first, second, "duplicate request ID", "restart"} {
		if !strings.Contains(log.String(), detail) {
			t.Errorf("missing %q in error log %s", detail, log.String())
		}
	}
}

func TestContainmentUnavailable(t *testing.T) {
	for _, incomplete := range []bool{false, true} {
		root := storeRoot(t)
		known := retained(t, root, "known", "prog")
		broken := retained(t, root, "broken", "prog")
		writeRecoveryFile(t, filepath.Join(root, broken, "request.json"), `{"format":2,"id":"`+broken+`","request_id":"broken"}`)
		want := ErrContainmentUnavailable
		if incomplete {
			damage(t, root, retained(t, root, "lost", "prog"))
			want = ErrRequestIndexIncomplete
		}
		f := fixtureWith(t, root, func(opts *Options) {
			opts.ContainmentAvailable = false
			opts.RunnerCommand = func(process.Dir) *exec.Cmd { t.Fatal("unexpected launch"); return nil }
		})
		before, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = f.Start(&process.Request{})
		if _, ok := errors.AsType[*process.InvalidError](err); !ok {
			t.Errorf("invalid request: %v", err)
		}
		for _, id := range []string{"fresh", ""} {
			request := &process.Request{ExpectedInstanceID: "other", RequestID: id, Argv: []string{"prog"}}
			mismatch := ErrAgentInstanceChanged
			if incomplete {
				mismatch = ErrRequestIndexIncomplete
			}
			if _, created, err := f.Start(request); created || !errors.Is(err, mismatch) {
				t.Errorf("wrong instance, id %q: created %v, error %v, want %v", id, created, err, mismatch)
			}
			request.ExpectedInstanceID = f.instanceID
			if p, created, err := f.Start(request); created || p != nil || !errors.Is(err, want) {
				t.Errorf("id %q: got %v, created %v, error %v, want %v", id, p, created, err, want)
			}
		}
		if after, err := os.ReadDir(root); err != nil || len(after) != len(before) || len(f.byRequestID) != 2 {
			t.Fatalf("directories %v, index %v, error %v", after, f.byRequestID, err)
		}
		if p, created, err := f.Start(&process.Request{RequestID: "known", Argv: []string{"prog"}}); created || err != nil || p == nil || p.ID != known {
			t.Errorf("replay: %v, %v, %v", p, created, err)
		}
		if _, created, err := f.Start(&process.Request{RequestID: "known", Argv: []string{"other"}}); created || !errors.Is(err, ErrRequestIDReused) {
			t.Errorf("conflict: %v, %v", created, err)
		}
		_, readErr := f.Get(broken)
		if _, created, err := f.Start(&process.Request{RequestID: "broken", Argv: []string{"prog"}}); created || err == nil || readErr == nil || err.Error() != readErr.Error() {
			t.Errorf("unreadable: %v, %v, want %v", created, err, readErr)
		}
	}
}
