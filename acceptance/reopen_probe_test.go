//go:build !acceptance_bundle

package acceptance

import (
	"github.com/bhilton/remote-agent/client"
	"os"
	"path/filepath"
	"testing"
)

func TestTemporaryReopen(t *testing.T) {
	covers(t, "LOG-3", "LOG-4", "ADR 0033")
	bothModes(t, func(t *testing.T, m agentMode) {
		a := m.start(t)
		dir := t.TempDir()
		p := filepath.Join(dir, "a.log")
		b := filepath.Join(dir, "b.log")
		paths := []string{p, b}
		writeLocal(t, p, "first")
		writeLocal(t, b, "base")
		before, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		init := collectOnce(t, a, paths, "")
		t.Logf("initial %q %v", init.events, init.data)
		saved := init.cursor
		restore := blockRead(t, p)
		defer restore()
		now, err := os.Stat(p)
		if err != nil || !os.SameFile(before, now) {
			t.Fatalf("identity %v", err)
		}
		file, err := os.Open(p)
		if err == nil {
			file.Close()
			t.Fatal("not blocked")
		}
		t.Logf("same identity, denied %v", err)
		appendLocal(t, b, "more")
		denied := collectOnce(t, a, paths, saved)
		t.Logf("denied once %q %v", denied.events, denied.data)
		f := follow(t, a, client.FollowOptions{Paths: paths, Cursor: saved})
		if err := f.read(); err != nil {
			t.Fatal(err)
		}
		t.Logf("denied live %q %v", f.events, f.data)
		checkpoint := f.cursor
		appendLocal(t, p, "tail")
		restore()
		after, err := os.Stat(p)
		if err != nil || !os.SameFile(before, after) {
			t.Fatal("identity changed")
		}
		requireLocal(t, p, "firsttail")
		f.until("delivery", func() bool {
			for _, x := range f.data {
				if x == "tail" || x == "firsttail" {
					return true
				}
			}
			return false
		})
		t.Logf("live recovery %q %v", f.events, f.data)
		f.close()
		for _, c := range []struct{ label, token string }{{"original", saved}, {"post-denial", checkpoint}, {"once-denial", denied.cursor}} {
			r := collectOnce(t, a, paths, c.token)
			t.Logf("%s %q %v", c.label, r.events, r.data)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		absent := collectOnce(t, a, paths, saved)
		t.Logf("missing control %q %v", absent.events, absent.data)
	})
}
