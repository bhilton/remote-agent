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

// Page is one page of the list of processes.
type Page struct {
	// Processes are the processes of the page that the filter selected,
	// oldest first. It is never nil.
	Processes []*process.Process
	// Next is the ID of the last process directory the page looked at,
	// when there are more after it. It is empty when the list has ended.
	// It can name a process that the filter left out, or one whose records
	// could not be read.
	Next string
}

// List returns a page of the processes that the filter selects, oldest
// first, starting after the ID after (empty starts with the oldest). after
// need not name a process that exists: it is a position. The page holds at
// most limit processes, which must be at least 1.
//
// List looks at no more than maxListedRecords records, so a page can be
// short or empty and still have a Next. It loads one record after the other
// and keeps only those the filter selects: it never holds more than the
// page and the record it looks at.
func (t *Tracker) List(filter Filter, after string, limit int) (Page, error) {
	if limit < 1 {
		return Page{}, fmt.Errorf("listing processes: the limit %d is below 1", limit)
	}
	ids, err := t.store.IDs()
	if err != nil {
		return Page{}, err
	}
	ids = ids[firstAfter(ids, after):]
	page := Page{Processes: []*process.Process{}}
	looked := 0
	for looked < len(ids) && looked < t.listBound && len(page.Processes) < limit {
		if p := t.listed(ids[looked]); p != nil && filter.matches(p) {
			page.Processes = append(page.Processes, p)
		}
		looked++
	}
	if looked < len(ids) {
		page.Next = ids[looked-1]
	}
	return page, nil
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
func (t *Tracker) listed(id string) *process.Process {
	p, err := t.store.Load(id)
	switch {
	case errors.Is(err, process.ErrNotFound):
		return nil
	case err != nil:
		t.reportUnreadable(id, err)
		return nil
	}
	return t.settled(p)
}
