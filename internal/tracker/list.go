package tracker

import (
	"errors"
	"fmt"
	"slices"

	"github.com/bhilton/remote-agent/internal/process"
)

// Filter selects processes in a list. The zero Filter selects all of them.
type Filter struct {
	// State, when not empty, selects processes in that state.
	State string
	// Labels selects processes that carry every one of these labels with
	// the given value.
	Labels map[string]string
}

func (f Filter) matches(p *process.Process) bool {
	if f.State != "" && p.State != f.State {
		return false
	}
	for name, value := range f.Labels {
		if got, ok := p.Labels[name]; !ok || got != value {
			return false
		}
	}
	return true
}

// maxListedRecords is the most records one call of List looks at, whatever
// its limit and filter. It bounds the time and memory one list request
// costs the agent (ADR 0039). Without it a filter that matches rarely
// would make one request read every record in the store.
const maxListedRecords = 1000

// List offers matches in order after the given ID (empty starts at the
// oldest). The callback gets the continuation that ending the page here
// would require. It accepts the match or defers it to the next page.
// The first match must be accepted or return an error so a walk advances.
//
// List returns the position to resume after, empty at the end. A page can
// be empty and still continue because even filtered and unreadable records
// count against maxListedRecords.
func (t *Tracker) List(filter Filter, after string, limit int, add func(*process.Process, string) (bool, error)) (string, error) {
	if limit < 1 {
		return "", fmt.Errorf("listing processes: the limit %d is below 1", limit)
	}
	ids, err := t.store.IDs()
	if err != nil {
		return "", err
	}
	ids = ids[firstAfter(ids, after):]
	var next string
	for i, id := range ids {
		if i == t.listBound || limit == 0 {
			break
		}
		position := id
		if i+1 == len(ids) {
			position = ""
		}
		p, err := t.listed(id)
		if err != nil {
			return "", err
		}
		if p != nil && filter.matches(p) {
			accepted, err := add(p, position)
			if err != nil {
				return "", err
			}
			if !accepted {
				// Moving past this match would lose it from the walk (ADR 0039).
				break
			}
			limit--
		}
		next = position
	}
	return next, nil
}

// firstAfter returns the index of the first ID in the sorted ids that sorts
// after after.
func firstAfter(ids []string, after string) int {
	i, found := slices.BinarySearch(ids, after)
	if found {
		i++
	}
	return i
}

// listed returns the process with the given ID, settled, or nil when it is
// no process to list. A directory that was never completed, or that was
// removed since its name was read, is left out without a word. One whose
// records cannot be read is reported and left out, so that one damaged
// directory does not hide the others. Both still count as looked at in
// List: reading them is work, and a store full of them must not make one
// request look further than the bound.
func (t *Tracker) listed(id string) (*process.Process, error) {
	p, err := t.store.Load(id)
	switch {
	case errors.Is(err, process.ErrNotFound):
		return nil, nil
	case err != nil:
		t.reportUnreadable(id, err)
		return nil, nil
	}
	return t.settled(p)
}
