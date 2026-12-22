package process

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestFinishedRejectsSubstitutedRecords(t *testing.T) {
	for _, name := range []string{"runner.ndjson", "verdict.json"} {
		for _, kind := range []string{"fifo", "symlink"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				dir := Dir(t.TempDir())
				path := dir.file(name)
				if kind == "fifo" {
					if err := unix.Mkfifo(path, 0600); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Symlink(path+".missing", path); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { _, err := dir.Finished(); done <- err }()
				select {
				case err := <-done:
					if err == nil {
						t.Error("accepted substituted record")
					}
				case <-time.After(time.Second):
					// Release a reader blocked in open so the failing test can finish.
					if f, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0); err == nil {
						f.Close()
					}
					t.Fatal("blocked reading substituted record")
				}
			})
		}
	}
}
