package files

import "testing"

func TestDiskSpacePath(t *testing.T) {
	for path, want := range map[string]string{
		`\\server\share`:     `\\server\share\`,
		`\\server\share\dir`: `\\server\share\dir\`,
		`\\server\share\`:    `\\server\share\`,
		`C:\`:                `C:\`,
	} {
		if got := diskSpacePath(path); got != want {
			t.Errorf("diskSpacePath(%q) = %q, want %q", path, got, want)
		}
	}
}
