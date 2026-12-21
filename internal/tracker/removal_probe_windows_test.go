package tracker

import (
	"github.com/bhilton/remote-agent/internal/fileio"
	"path/filepath"
	"testing"
	"time"
)

// TestReaderDuringDelete checks both legal directory withdrawal outcomes
// while a state reader holds the request file.
func TestReaderDuringDelete(t *testing.T) {
	f := newFixture(t)
	p := f.finishedWithRequestID("reader")
	file, err := fileio.Open(filepath.Join(f.root, p.ID, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	removal := f.Delete(p.ID)
	t.Logf("withdraw while reading: %v", removal)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	req := standIn("exit:0")
	req.RequestID = "reader"
	if removal != nil {
		old, created, err := f.Start(req)
		if err != nil || created || old.ID != p.ID {
			t.Fatalf("after failed withdrawal: %+v %t %v", old, created, err)
		}
		if err := f.Delete(p.ID); err != nil {
			t.Fatal(err)
		}
	}
	got, created, err := f.Start(req)
	if err != nil || !created || got.ID == p.ID {
		t.Fatalf("after removal %+v %t %v", got, created, err)
	}
	f.started = append(f.started, got.ID)
	requireExited(t, f.waitFinished(got.ID), 0)
	f.RemoveExpired(time.Now())
}
