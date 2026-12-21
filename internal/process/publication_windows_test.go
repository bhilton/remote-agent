package process

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestPublication isolates the real record operations from runners and HTTP.
func TestPublication(t *testing.T) {
	root := t.TempDir()
	var missing, complete, conflict, early, other atomic.Int64
	affected := 0
	for i := range 300 {
		d := Dir(filepath.Join(root, fmt.Sprint(i)))
		if err := os.MkdirAll(filepath.Dir(d.stopFile()), 0700); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC()
		var group, ready sync.WaitGroup
		var done atomic.Bool
		before := conflict.Load()
		ready.Add(8)
		for range 8 {
			group.Go(func() {
				ready.Done()
				for !done.Load() {
					r, err := d.StopRequest()
					switch {
					case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
						if !done.Load() {
							early.Add(1)
						}
						conflict.Add(1)
					case err != nil:
						other.Add(1)
						return
					case r == nil:
						missing.Add(1)
						continue
					case r.Time.Equal(at):
						complete.Add(1)
					default:
						other.Add(1)
					}
					return
				}
			})
		}
		ready.Wait()
		err := d.RequestStop(at)
		done.Store(true)
		group.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if conflict.Load() != before {
			affected++
		}
		if r, err := d.StopRequest(); err != nil || r == nil || !r.Time.Equal(at) {
			t.Fatalf("after publication: %+v %v", r, err)
		}
	}
	t.Logf("publications=300 affected=%d missing=%d complete=%d sharing=%d observedBeforeDone=%d other=%d postReturnOK=300", affected, missing.Load(), complete.Load(), conflict.Load(), early.Load(), other.Load())
	if other.Load() != 0 {
		t.Fail()
	}
}

// TestHandle holds one extra handle across publication to isolate DELETE access.
func TestHandle(t *testing.T) {
	for _, access := range []uint32{0, windows.DELETE} {
		d := Dir(t.TempDir())
		at := time.Now().UTC()
		if err := d.RequestStop(at); err != nil {
			t.Fatal(err)
		}
		path := d.stopFile()
		tmp := path + ".hold"
		if err := os.Rename(path, tmp); err != nil {
			t.Fatal(err)
		}
		name, err := windows.UTF16PtrFromString(tmp)
		if err != nil {
			t.Fatal(err)
		}
		const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
		h, err := windows.CreateFile(name, access, share|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if h != windows.InvalidHandle {
				windows.CloseHandle(h)
			}
		})
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
		r, e := d.StopRequest()
		t.Logf("holder access=%x StopRequest=%+v error=%v", access, r, e)
		if access == 0 && (e != nil || r == nil || !r.Time.Equal(at)) || access != 0 && !errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
			t.Fail()
		}
		dst, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []uint32{share, share | windows.FILE_SHARE_DELETE} {
			reader, err := windows.CreateFile(dst, windows.GENERIC_READ, mode, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			t.Logf("holder access=%x reader share=%x error=%v", access, mode, err)
			if err == nil {
				windows.CloseHandle(reader)
			}
			if access != 0 && mode == share {
				if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
					t.Fail()
				}
			} else if err != nil {
				t.Fail()
			}
		}
		if err := windows.CloseHandle(h); err != nil {
			t.Fatal(err)
		}
		h = windows.InvalidHandle
		if r, err := d.StopRequest(); err != nil || r == nil || !r.Time.Equal(at) {
			t.Fatal(r, err)
		}
	}
}
