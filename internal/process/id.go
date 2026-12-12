package process

import (
	"crypto/rand"
	"encoding/binary"
	"strings"
	"time"
)

const (
	// idAlphabet is Crockford's base 32: no I, L, O or U, so an ID survives
	// being read aloud or retyped, and upper case only, so it names the same
	// directory on a file system that ignores case.
	idAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	// idLength is 10 characters of time and 16 of randomness.
	idLength     = 26
	idTimeLength = 10
)

// IDs makes process IDs. An ID is a ULID: 48 bits of time in milliseconds
// followed by 80 random bits, written as 26 characters. IDs made by one
// generator sort in the order they were made, which is the order a list of
// processes is returned in. A generator that is started with StartAfter
// also makes IDs that sort after a given one, which is how the order holds
// across agent restarts. The random part makes an ID unique across agent
// restarts and impossible to guess from another one.
//
// IDs is not safe for use by several goroutines.
type IDs struct {
	lastMilliseconds uint64
}

// Next returns a new ID for a process accepted at now.
func (g *IDs) Next(now time.Time) string {
	milliseconds := uint64(now.UnixMilli())
	// Two IDs in the same millisecond would sort by their random parts. The
	// time part is moved on instead, so that the order stays the order of
	// creation. It also keeps the order when the clock steps back.
	if milliseconds <= g.lastMilliseconds {
		milliseconds = g.lastMilliseconds + 1
	}
	g.lastMilliseconds = milliseconds

	var random [10]byte
	// rand.Read never fails; it ends the program if the system has no
	// randomness to give.
	_, _ = rand.Read(random[:])
	return encodeID(milliseconds, random)
}

// StartAfter makes every later ID sort after id, which must have the form of
// an ID. Next then moves the time part on for as long as the clock is not
// past it, as it does when the clock steps back within one run. It never
// takes the generator back.
func (g *IDs) StartAfter(id string) {
	g.lastMilliseconds = max(g.lastMilliseconds, decodeIDTime(id))
}

// decodeIDTime returns the time part of an ID, in milliseconds.
func decodeIDTime(id string) uint64 {
	var milliseconds uint64
	for i := range idTimeLength {
		milliseconds = milliseconds<<5 | uint64(strings.IndexByte(idAlphabet, id[i]))
	}
	return milliseconds
}

func encodeID(milliseconds uint64, random [10]byte) string {
	var id [idLength]byte
	for i := idTimeLength - 1; i >= 0; i-- {
		id[i] = idAlphabet[milliseconds&31]
		milliseconds >>= 5
	}
	// The 80 random bits are taken five at a time from the low end.
	high := uint64(binary.BigEndian.Uint16(random[:2]))
	low := binary.BigEndian.Uint64(random[2:])
	for i := idLength - 1; i >= idTimeLength; i-- {
		id[i] = idAlphabet[low&31]
		low = low>>5 | (high&31)<<59
		high >>= 5
	}
	return string(id[:])
}

// ValidID reports whether id has the form of a process ID. Anything that
// comes from a client is checked with it before it is used as a directory
// name.
func ValidID(id string) bool {
	if len(id) != idLength {
		return false
	}
	for _, char := range id {
		if !strings.ContainsRune(idAlphabet, char) {
			return false
		}
	}
	return true
}
