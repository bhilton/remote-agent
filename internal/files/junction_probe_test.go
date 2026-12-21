package files

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestMountSubstitute(t *testing.T) {
	const drive = `\??\C:\test\outside`
	const volume = `\??\Volume{12345678-1234-1234-1234-123456789abc}\`
	// The display name can come first and suggest the opposite conclusion.
	record := func(display, target string) []byte {
		var b []byte
		put := func(n int) { b = binary.LittleEndian.AppendUint16(b, uint16(n)) }
		p, s := utf16.Encode([]rune(display)), utf16.Encode([]rune(target))
		b = binary.LittleEndian.AppendUint32(b, 0xa0000003)
		put(8 + 2*(len(p)+len(s)+2))
		put(0)
		put(2 * (len(p) + 1))
		put(2 * len(s))
		put(0)
		put(2 * len(p))
		for _, name := range [][]uint16{p, s} {
			for _, unit := range name {
				put(int(unit))
			}
			put(0)
		}
		return b
	}
	for _, tc := range []struct{ display, target string }{{drive, volume}, {volume, drive}, {"", drive}} {
		if got := mountSubstitute(record(tc.display, tc.target)); got != tc.target {
			t.Errorf("got %q, want %q", got, tc.target)
		}
	}
	first := record("", drive)
	copy(first[16:], first[18:])
	first[8], first[12] = 0, first[10]+2
	if got := mountSubstitute(first); got != drive {
		t.Errorf("substitute first yielded %q, want %q", got, drive)
	}
	valid := record("", drive)
	for n := range len(valid) {
		if got := mountSubstitute(valid[:n]); got != "" {
			t.Fatalf("%d bytes yielded %q", n, got)
		}
	}
	for name, corrupt := range map[string]func([]byte){
		"wrong tag":          func(b []byte) { b[0]++ },
		"short payload":      func(b []byte) { b[4] = 8 },
		"odd offset":         func(b []byte) { b[8]++ },
		"odd length":         func(b []byte) { b[10]-- },
		"outside buffer":     func(b []byte) { b[9] = 255 },
		"oversized length":   func(b []byte) { b[11] = 255 },
		"embedded NUL":       func(b []byte) { b[18] = 0 },
		"unpaired surrogate": func(b []byte) { b[19] = 0xd8 },
	} {
		b := record("", drive)
		corrupt(b)
		if got := mountSubstitute(b); got != "" {
			t.Errorf("%s yielded %q", name, got)
		}
	}
}

// TestChildJunctionTarget limits removal to the known local fixture targets.
func TestChildJunctionTarget(t *testing.T) {
	const target = `D:\runner\work\mount`
	if !childJunctionTarget(`\??\D:\runner\work\mount`, target) {
		t.Fatal("refused the exact drive-qualified junction target")
	}
	if childJunctionTarget(`\??\D:\runner\work\other`, target) {
		t.Fatal("accepted an unexpected directory")
	}
	for _, path := range []string{
		"", `D:\`, `D:relative`, `1:\dir`, `D:\..\dir`, `D:\.\dir`,
		`D:\dir\`, `D:\\dir`, `D:/dir`, `D:\dir:stream`,
		`Volume{12345678-1234-1234-1234-123456789abc}\`,
		`UNC\server\share\dir`, `\Device\HarddiskVolume1\dir`,
	} {
		if childJunctionTarget(`\??\`+path, path) {
			t.Errorf("accepted %q", path)
		}
	}
	for _, raw := range []string{"", target, `\\?\` + target} {
		if childJunctionTarget(raw, target) {
			t.Errorf("accepted substitute %q", raw)
		}
	}
}
