package files

import (
	"encoding/binary"
	"regexp"
	"slices"
	"unicode/utf16"
)

// mountSubstitute reads the native target from a mount-point
// REPARSE_DATA_BUFFER. The print name is only for display.
func mountSubstitute(record []byte) string {
	const mountPointTag = 0xa0000003
	le := binary.LittleEndian
	if len(record) < 16 || le.Uint32(record) != mountPointTag {
		return ""
	}
	// ReparseDataLength excludes the common header. Byte offsets start
	// after the four 16-bit fields that follow that header.
	size := int(le.Uint16(record[4:]))
	if size+8 != len(record) || size%2 != 0 {
		return ""
	}
	path := record[16:]
	offset := int(le.Uint16(record[8:]))
	length := int(le.Uint16(record[10:]))
	if offset%2 != 0 || length%2 != 0 || offset+length > len(path) {
		return ""
	}
	units := make([]uint16, length/2)
	for i := range units {
		units[i] = le.Uint16(path[offset+2*i:])
		if units[i] == 0 {
			return ""
		}
	}
	// Decode replaces lone surrogates with U+FFFD. Round-trip to
	// distinguish malformed names from a literal replacement character.
	name := utf16.Decode(units)
	if !slices.Equal(utf16.Encode(name), units) {
		return ""
	}
	return string(name)
}

// Only the hosted fixture's simple drive paths qualify. Reject ambiguous
// components instead of cleaning the substitute into an expected name.
var fixtureDrivePath = regexp.MustCompile(`^[A-Za-z]:(\\[A-Za-z0-9_-]+)+$`)

func childJunctionTarget(raw, expected string) bool {
	return raw == `\??\`+expected && fixtureDrivePath.MatchString(expected)
}
