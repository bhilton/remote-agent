package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureZip(t *testing.T, names ...string) []byte {
	t.Helper()
	return zipWithWheel(t, nil, names...)
}

func zipWithWheel(t *testing.T, wheel []byte, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		h := &zip.FileHeader{Name: name}
		if name == "link" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		f, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if name == "wheels/one.whl" {
			if wheel == nil {
				wheel = fixtureZip(t, "pkg.py")
			}
			if _, err := f.Write(wheel); err != nil {
				t.Fatal(err)
			}
		}
		if name == "link" {
			if _, err := f.Write([]byte("../escape")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestForbiddenArchiveEntries(t *testing.T) {
	for _, name := range []string{"../escape", "/escape", "bad:data", `..\escape`, "link", "same"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "python.zip"), fixtureZip(t, "same", name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := unpack(t.Context(), dir, "python", ""); err == nil {
			t.Fatalf("accepted %q", name)
		}
		if _, err := os.Stat(filepath.Join(dir, "escape")); !os.IsNotExist(err) {
			t.Fatal("wrote outside destination")
		}
	}
}

func TestClosedProjectLayout(t *testing.T) {
	unpackProject := func(t *testing.T, extra ...string) error {
		t.Helper()
		dir := t.TempDir()
		files := []string{"pyproject.toml", "plugin.py", "uv.lock", "wheels/one.whl"}
		b := fixtureZip(t, append(files, extra...)...)
		if err := os.WriteFile(filepath.Join(dir, "project.zip"), b, 0600); err != nil {
			t.Fatal(err)
		}
		return unpack(t.Context(), dir, "project", "plugin.py")
	}
	// A broken wheel would reject every archive before reaching the extra entry.
	t.Run("valid", func(t *testing.T) {
		if err := unpackProject(t); err != nil {
			t.Fatal(err)
		}
	})
	for _, name := range []string{".venv/bin/python", ".VENV/", "setup.py", "uv.toml", "wheels/source.tar.gz", "wheels/nested/example.whl", "extra.py"} {
		t.Run(name, func(t *testing.T) {
			err := unpackProject(t, name)
			if err == nil || !strings.Contains(err.Error(), "unexpected project") || !strings.Contains(err.Error(), strings.TrimSuffix(name, "/")) {
				t.Fatalf("expected layout rejection for %q, got %v", name, err)
			}
		})
	}
}

func TestExpansionLimit(t *testing.T) {
	// Patch the declared size in the central directory instead of expanding a large fixture.
	data := fixtureZip(t, "large")
	pos := bytes.Index(data, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(data[pos+24:], maxExpandedBytes+1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "python.zip"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := unpack(t.Context(), dir, "python", ""); err == nil || err.Error() != "archive expands beyond limit" {
		t.Fatalf("unexpected size check: %v", err)
	}
}

func TestEntryCountLimit(t *testing.T) {
	names := make([]string, maxEntries+1)
	for i := range names {
		names[i] = "empty/"
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "python.zip"), fixtureZip(t, names...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := unpack(t.Context(), dir, "python", ""); err == nil || err.Error() != "too many ZIP entries" {
		t.Fatalf("unexpected count check: %v", err)
	}
}

func TestNestedWheelLimits(t *testing.T) {
	large := fixtureZip(t, "large")
	off := bytes.Index(large, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(large[off+24:], maxExpandedBytes)
	names := make([]string, maxEntries-2)
	for i := range names {
		names[i] = "empty/"
	}
	for name, wheel := range map[string][]byte{"expanded": large, "escape": fixtureZip(t, "../escape"), "link": fixtureZip(t, "link"), "too many": fixtureZip(t, names...)} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			project := zipWithWheel(t, wheel, "plugin.py", "uv.lock", "pyproject.toml", "wheels/one.whl")
			if err := os.WriteFile(filepath.Join(dir, "project.zip"), project, 0600); err != nil {
				t.Fatal(err)
			}
			if err := unpack(t.Context(), dir, "project", "plugin.py"); err == nil {
				t.Fatal("invalid wheel accepted")
			}
		})
	}
}
