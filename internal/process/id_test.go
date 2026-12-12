package process

import (
	"sort"
	"testing"
	"time"
)

func TestIDsHaveTheDocumentedForm(t *testing.T) {
	var ids IDs
	id := ids.Next(time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC))
	if !ValidID(id) {
		t.Errorf("ValidID(%q) = false for an ID the generator made", id)
	}
	if len(id) != 26 {
		t.Errorf("the ID %q has %d characters, want 26", id, len(id))
	}
}

// IDs sort in the order they were made, also within one millisecond and when
// the clock steps back. A list of processes is in that order.
func TestIDsSortInTheOrderTheyWereMade(t *testing.T) {
	var ids IDs
	now := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	times := []time.Time{now, now, now, now.Add(time.Second), now.Add(-time.Hour), now.Add(-time.Hour), now.Add(time.Minute)}
	made := make([]string, 0, len(times))
	for _, at := range times {
		made = append(made, ids.Next(at))
	}
	if !sort.StringsAreSorted(made) {
		t.Errorf("the IDs are not in the order they were made: %q", made)
	}
	seen := map[string]bool{}
	for _, id := range made {
		if seen[id] {
			t.Errorf("the ID %q was made twice", id)
		}
		seen[id] = true
	}
}

// The encoding is the one of a ULID, so that the time can be read from an ID
// with any tool that knows them.
func TestEncodeID(t *testing.T) {
	cases := map[string]struct {
		milliseconds uint64
		random       [10]byte
		want         string
	}{
		"zero":       {0, [10]byte{}, "00000000000000000000000000"},
		"all ones":   {1<<48 - 1, [10]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255}, "7ZZZZZZZZZZZZZZZZZZZZZZZZZ"},
		"low bits":   {1, [10]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 1}, "00000000010000000000000001"},
		"high bits":  {1 << 47, [10]byte{0x80}, "4000000000G000000000000000"},
		"known time": {1469918176385, [10]byte{}, "01ARYZ6S410000000000000000"},
	}
	for name, tc := range cases {
		if got := encodeID(tc.milliseconds, tc.random); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}

// A process ID from a client becomes a directory name, so anything that is
// not an ID must be refused before it gets there.
func TestValidIDRefusesWhatIsNotAnID(t *testing.T) {
	for _, id := range []string{
		"",
		"..",
		"01ARYZ6S41000000000000000",    // too short
		"01ARYZ6S4100000000000000000",  // too long
		"01aryz6s410000000000000000",   // lower case
		"01ARYZ6S41000000000000000I",   // a letter that is not in the alphabet
		"../../../../../../etc/passwd", // 26 characters would still hold a separator
		"01ARYZ6S41/000000000000000",
		"01ARYZ6S41\\000000000000000",
		"01ARYZ6S41.000000000000000",
	} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
	}
}

// The time part of an ID can be read back, which is how a generator learns
// where to continue.
func TestDecodeIDTime(t *testing.T) {
	for _, milliseconds := range []uint64{0, 1, 1469918176385, 1<<48 - 1} {
		id := encodeID(milliseconds, [10]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255})
		if got := decodeIDTime(id); got != milliseconds {
			t.Errorf("decodeIDTime(%s) = %d, want %d", id, got, milliseconds)
		}
	}
}

// A generator started after an ID that is ahead of the clock makes IDs that
// sort after it. An agent that starts with its clock set back must not give
// a new process an ID before the ones in its store (ADR 0039).
func TestIDsStartedAfterAnIDAheadOfTheClock(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	var earlier IDs
	// The random part of the newest ID is the largest there is, so only a
	// later time part sorts after it.
	newest := earlier.Next(now.Add(24 * time.Hour))[:idTimeLength] + "ZZZZZZZZZZZZZZZZ"

	var ids IDs
	ids.StartAfter(newest)
	first, second := ids.Next(now), ids.Next(now)
	if first <= newest || second <= first {
		t.Errorf("after %s the generator made %s and then %s, want both after it and in order", newest, first, second)
	}
}

// A generator started after an ID behind the clock goes by the clock: the
// time part of an ID is the time of acceptance whenever the clock allows.
func TestIDsStartedAfterAnIDBehindTheClock(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	var earlier IDs
	older := earlier.Next(now.Add(-24 * time.Hour))

	var ids IDs
	ids.StartAfter(older)
	if got, want := decodeIDTime(ids.Next(now)), uint64(now.UnixMilli()); got != want {
		t.Errorf("the ID has the time %d, want the clock's, %d", got, want)
	}
}

// Starting after an older ID never takes back what the generator has
// already made.
func TestIDsStartAfterDoesNotGoBack(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC)
	var ids IDs
	made := ids.Next(now)
	var earlier IDs
	ids.StartAfter(earlier.Next(now.Add(-time.Hour)))
	if next := ids.Next(now.Add(-2 * time.Hour)); next <= made {
		t.Errorf("the generator made %s after %s", next, made)
	}
}
