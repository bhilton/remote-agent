package files

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestShortUploadCollision(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "0ABCDEFG.UPL")
	writeFile(t, existing, "old")
	calls := 0
	random := func() string {
		calls++
		if calls == 1 {
			return "ABCDEFG"
		}
		return "HIJKLMN"
	}
	file, err := createShortUpload(dir, "0", random)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || filepath.Base(file.Name()) != "0HIJKLMN.UPL" {
		t.Fatalf("created %q after %d attempts", file.Name(), calls)
	}
	requireContent(t, existing, "old")
	if _, err := createShortUpload(dir, "0", random); !errors.Is(err, fs.ErrExist) {
		t.Errorf("repeated collision: %v, want ErrExist", err)
	}
	calls = 0
	if _, err := createShortUpload(filepath.Join(dir, "missing"), "0", random); !errors.Is(err, fs.ErrNotExist) || calls != 1 {
		t.Errorf("missing parent: %v after %d attempts", err, calls)
	}
}

func TestRootedUploadLinkTarget(t *testing.T) {
	if got := uploadLinkTarget(`C:\dir\`, `\file`); got != `C:\file` {
		t.Errorf("rooted target resolved to %q", got)
	}
}
