package tracker

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
)

// recordsIn writes the records of n more processes straight into the store
// at root, without starting any, and returns their IDs, oldest first. They
// sort after everything the store holds, as the tracker's own would.
// Process i of a call carries the label "i" with its index as the value. A
// tracker settles such a process when it reads it: with no runner, it
// finishes with the outcome interrupted.
func recordsIn(t *testing.T, root string, n int) []string {
	t.Helper()
	store := process.NewStore(root)
	held, err := store.IDs()
	if err != nil {
		t.Fatal(err)
	}
	var generator process.IDs
	if len(held) > 0 {
		generator.StartAfter(held[len(held)-1])
	}
	now := time.Now()
	ids := make([]string, 0, n)
	for i := range n {
		request := standIn("exit:0")
		request.Labels = map[string]string{"i": strconv.Itoa(i)}
		if err := request.Normalize(); err != nil {
			t.Fatal(err)
		}
		id := generator.Next(now)
		if _, err := store.Create(id, request, now, ""); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// damage makes the records of a process impossible to read.
func damage(t *testing.T, root, id string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, id, "request.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// reportedUnreadable reports whether the log holds the warning that the
// records of the process cannot be read.
func reportedUnreadable(log, id string) bool {
	for line := range strings.SplitSeq(log, "\n") {
		if strings.Contains(line, "the records of a process cannot be read") && strings.Contains(line, id) {
			return true
		}
	}
	return false
}

func idsOf(processes []*process.Process) []string {
	ids := []string{}
	for _, p := range processes {
		ids = append(ids, p.ID)
	}
	return ids
}

type page struct {
	Processes []*process.Process
	Next      string
}

func (f *fixture) page(filter Filter, after string, limit int) page {
	f.t.Helper()
	var result page
	next, err := f.List(filter, after, limit, func(p *process.Process, _ string) (bool, error) {
		result.Processes = append(result.Processes, p)
		return true, nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	result.Next = next
	return result
}

func requirePage(t *testing.T, what string, page page, next string, want ...string) {
	t.Helper()
	if got := idsOf(page.Processes); !slices.Equal(got, want) {
		t.Errorf("%s: the page holds %v, want %v", what, got, want)
	}
	if page.Next != next {
		t.Errorf("%s: the page continues at %q, want %q", what, page.Next, next)
	}
}

// selectIndex is a filter for the processes of recordsIn with one index.
func selectIndex(i int) Filter {
	return Filter{Labels: map[string]string{"i": strconv.Itoa(i)}}
}

// One request looks at no more records than the bound, however few of them
// the filter selects: the page is then short or empty and names where to
// go on, and a walk that follows it shows every selected process once.
func TestListLooksAtNoMoreThanTheBound(t *testing.T) {
	root := storeRoot(t)
	ids := recordsIn(t, root, 12)
	f := fixtureAt(t, root, "")
	f.listBound = 5

	page := f.page(selectIndex(7), "", 10)
	requirePage(t, "the first records hold none that is selected", page, ids[4])
	page = f.page(selectIndex(7), page.Next, 10)
	requirePage(t, "the second look", page, ids[9], ids[7])
	page = f.page(selectIndex(7), page.Next, 10)
	requirePage(t, "the rest", page, "")

	// The whole list in pages of at most two, five records a request.
	var walked []string
	pages := 0
	for after := ""; ; {
		page := f.page(Filter{}, after, 2)
		pages++
		if len(page.Processes) > 2 {
			t.Fatalf("a page holds %d processes, more than the limit", len(page.Processes))
		}
		walked = append(walked, idsOf(page.Processes)...)
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	if !slices.Equal(walked, ids) || pages != 6 {
		t.Errorf("the walk showed %v in %d pages, want every process once in 6", walked, pages)
	}
}

// A request does not load a record past the point where it stops: neither
// past the bound nor past a full page. A damaged record there would be
// reported if it were read.
func TestListLoadsNothingPastWhereItStops(t *testing.T) {
	root := storeRoot(t)
	ids := recordsIn(t, root, 4)
	f := fixtureAt(t, root, "")
	damage(t, root, ids[2])
	f.listBound = 2

	requirePage(t, "at the bound", f.page(Filter{Labels: map[string]string{"i": "none"}}, "", 10), ids[1])
	requirePage(t, "a full page", f.page(Filter{}, "", 1), ids[0], ids[0])
	if reportedUnreadable(f.log.String(), ids[2]) {
		t.Errorf("a record after the end of the page was read:\n%s", f.log)
	}
}

// Next is present exactly when there are names after the last record the
// request passed, and a position need not be the ID of a process.
func TestListNextAtTheEdges(t *testing.T) {
	root := storeRoot(t)
	ids := recordsIn(t, root, 4)
	f := fixtureAt(t, root, "")

	requirePage(t, "a page that ends at the last name", f.page(Filter{}, "", 4), "", ids...)
	requirePage(t, "a page that stops one before the last", f.page(Filter{}, "", 3), ids[2], ids[:3]...)
	requirePage(t, "after the last name", f.page(Filter{}, ids[3], 4), "")
	requirePage(t, "after every name", f.page(Filter{}, "7ZZZZZZZZZZZZZZZZZZZZZZZZZ", 4), "")
	requirePage(t, "after an ID before every name", f.page(Filter{}, "00000000000000000000000000", 4), "", ids...)
	// The same time as the second process and the largest random part:
	// after the second and before the third, which is later.
	between := ids[1][:10] + strings.Repeat("Z", 16)
	requirePage(t, "after an ID between two names", f.page(Filter{}, between, 4), "", ids[2], ids[3])
	requirePage(t, "after a name", f.page(Filter{}, ids[1], 1), ids[2], ids[2])
}

// A directory whose records cannot be read, and one that was never
// completed, are left out of a page but count as looked at, and the walk
// goes on past them.
func TestListGoesOnPastWhatIsNoProcess(t *testing.T) {
	root := storeRoot(t)
	ids := recordsIn(t, root, 3)
	var generator process.IDs
	generator.StartAfter(ids[2])
	incomplete := generator.Next(time.Now())
	if err := os.Mkdir(filepath.Join(root, incomplete), 0o755); err != nil {
		t.Fatal(err)
	}
	last := recordsIn(t, root, 1)[0]
	f := fixtureAt(t, root, "")
	damage(t, root, ids[1])
	f.listBound = 3

	requirePage(t, "with a damaged record", f.page(Filter{}, "", 10), ids[2], ids[0], ids[2])
	requirePage(t, "with a directory never completed", f.page(Filter{}, ids[2], 10), "", last)
	if !reportedUnreadable(f.log.String(), ids[1]) {
		t.Errorf("the damaged record is not reported:\n%s", f.log)
	}
	if reportedUnreadable(f.log.String(), incomplete) {
		t.Errorf("the directory that was never completed is reported as damaged:\n%s", f.log)
	}
}

// A limit below 1 is a mistake of the caller, not a request for nothing or
// for everything.
func TestListRefusesALimitBelowOne(t *testing.T) {
	f := newFixture(t)
	if _, err := f.List(Filter{}, "", 0, nil); err == nil {
		t.Error("a limit of 0 is accepted")
	}
}

// A list holds the processes that the filter selects, oldest first, in
// whatever state they are.
func TestList(t *testing.T) {
	f := newFixture(t)
	gate := f.gate()
	labelled := func(steps string, labels map[string]string) *process.Request {
		r := standIn(steps)
		r.Labels = labels
		return r
	}
	done := f.start(labelled("exit:0", map[string]string{"suite": "smoke", "run": "1"}))
	running := f.start(labelled(gate.await(), map[string]string{"suite": "smoke", "run": "2"}))
	other := f.start(labelled("exit:0", map[string]string{"suite": "full"}))
	f.waitFinished(done.ID)
	f.waitFinished(other.ID)
	f.waitRunning(running.ID)

	cases := map[string]struct {
		filter Filter
		want   []string
	}{
		"everything, oldest first": {Filter{}, []string{done.ID, running.ID, other.ID}},
		"by state":                 {Filter{State: process.StateRunning}, []string{running.ID}},
		"finished":                 {Filter{State: process.StateFinished}, []string{done.ID, other.ID}},
		"by label":                 {Filter{Labels: map[string]string{"suite": "smoke"}}, []string{done.ID, running.ID}},
		"by two labels":            {Filter{Labels: map[string]string{"suite": "smoke", "run": "2"}}, []string{running.ID}},
		"by label and state":       {Filter{State: process.StateFinished, Labels: map[string]string{"suite": "smoke"}}, []string{done.ID}},
		"label with another value": {Filter{Labels: map[string]string{"suite": "none"}}, nil},
		"label nobody has":         {Filter{Labels: map[string]string{"owner": ""}}, nil},
	}
	for name, tc := range cases {
		requirePage(t, name, f.page(tc.filter, "", 100), "", tc.want...)
	}
}

func TestListDefersMatchAfterUnreadableDirectoryAtBound(t *testing.T) {
	root := storeRoot(t)
	ids := recordsIn(t, root, 4)
	f := fixtureAt(t, root, "")
	damage(t, root, ids[1])
	f.listBound = 3
	var offered []string
	next, err := f.List(Filter{}, "", 10, func(p *process.Process, position string) (bool, error) {
		offered = append(offered, p.ID)
		return p.ID == ids[0], nil
	})
	if err != nil || next != ids[1] || !slices.Equal(offered, []string{ids[0], ids[2]}) {
		t.Fatalf("offered %v, next %q, err %v, want to resume after the damaged record %s", offered, next, err, ids[1])
	}
	requirePage(t, "deferred match", f.page(Filter{}, next, 10), "", ids[2:]...)
}
