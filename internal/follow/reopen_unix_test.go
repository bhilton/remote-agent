//go:build unix

package follow

import (
	"github.com/bhilton/remote-agent/internal/files"
	"os"
	"testing"
)

func TestReopenPositions(t *testing.T) {
	for _, rotation := range []bool{false, true} {
		d := newLogDir(t)
		d.write("app", "first")
		live := d.follower("", "app")
		d.pass(live)
		cursor := live.Cursor()
		if rotation {
			d.rename("app", "archive")
		}
		path := d.path("app")
		if rotation {
			path = d.path("archive")
		}
		if err := os.Chmod(path, 0200); err != nil {
			t.Fatal(err)
		}
		id, err := files.IdentityAt(path)
		if err != nil || id != live.files[0].id {
			t.Fatal(err)
		}
		if f, err := files.Open(path); err == nil {
			f.Close()
			t.Fatal("open succeeded")
		}
		r := d.follower(cursor, "app")
		events := d.pass(r)
		positions, err := decodeCursor(r.Cursor())
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("renamed=%t known identity, denied: events=%v cursor positions=%d", rotation, events, len(positions))
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if rotation {
			d.append("archive", "tail")
		} else {
			d.append("app", "tail")
		}
		t.Logf("renamed=%t uninterrupted=%v resumed=%v original=%v", rotation, d.pass(live), d.pass(r), d.pass(d.follower(cursor, "app")))
	}
}
