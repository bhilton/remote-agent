package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// idsOf returns the IDs of the listed processes, in order.
func idsOf(processes []client.Process) []string {
	ids := make([]string, 0, len(processes))
	for _, p := range processes {
		ids = append(ids, p.ID)
	}
	return ids
}

// list returns the IDs of the processes that the filter selects.
func list(t *testing.T, agent *Agent, filter client.ProcessFilter) []string {
	t.Helper()
	processes, err := agent.Client.Processes(context.Background(), filter)
	if err != nil {
		t.Fatalf("listing processes: %v", err)
	}
	return idsOf(processes)
}

func requireIDs(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: got %v, want %v", what, got, want)
			return
		}
	}
}

// Every command is tracked: the agent lists the processes it has records
// of, oldest first, finished ones included, and a list can be narrowed by
// state and by label.
func TestProcessesAreListed(t *testing.T) {
	covers(t, "PROC-2", "CONN-4")
	t.Parallel()
	agent := startAgent(t)
	if ids := list(t, agent, client.ProcessFilter{}); len(ids) != 0 {
		t.Fatalf("a new agent lists %v, want no processes", ids)
	}
	hold := newGate(t)
	first := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0"), Labels: map[string]string{"suite": "a", "part": "1"}})
	second := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("await:" + hold.path), Labels: map[string]string{"suite": "a", "part": "2"}})
	third := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:1"), Labels: map[string]string{"suite": "b"}})
	waitFinished(t, agent, first.ID)
	waitFinished(t, agent, third.ID)
	waitRunning(t, agent, second.ID)

	requireIDs(t, "all", list(t, agent, client.ProcessFilter{}), first.ID, second.ID, third.ID)
	requireIDs(t, "running", list(t, agent, client.ProcessFilter{State: client.StateRunning}), second.ID)
	requireIDs(t, "finished", list(t, agent, client.ProcessFilter{State: client.StateFinished}), first.ID, third.ID)
	requireIDs(t, "accepted", list(t, agent, client.ProcessFilter{State: client.StateAccepted}))
	requireIDs(t, "suite a", list(t, agent, client.ProcessFilter{Labels: map[string]string{"suite": "a"}}), first.ID, second.ID)
	requireIDs(t, "suite a, part 2", list(t, agent, client.ProcessFilter{Labels: map[string]string{"suite": "a", "part": "2"}}), second.ID)
	requireIDs(t, "suite a, finished", list(t, agent,
		client.ProcessFilter{State: client.StateFinished, Labels: map[string]string{"suite": "a"}}), first.ID)
	requireIDs(t, "no such label", list(t, agent, client.ProcessFilter{Labels: map[string]string{"suite": "c"}}))

	// A second client sees the same processes: there is no ownership.
	other, err := client.New(agent.BaseURL, client.WithHTTPClient(agent.HTTP))
	if err != nil {
		t.Fatal(err)
	}
	seen, err := other.Process(context.Background(), second.ID, client.ProcessOptions{})
	if err != nil || seen.State != client.StateRunning || seen.Labels["part"] != "2" {
		t.Errorf("another client sees %+v (%v), want the running process", seen, err)
	}

	hold.open()
	requireExited(t, waitFinished(t, agent, second.ID), 0)
}

// pageOf returns one page of the list of processes.
func pageOf(t *testing.T, agent *Agent, opts client.ProcessPageOptions) *client.ProcessPage {
	t.Helper()
	page, err := agent.Client.ProcessPage(context.Background(), opts)
	if err != nil {
		t.Fatalf("listing processes with %+v: %v", opts, err)
	}
	return page
}

// walk goes through the list page by page, as a client is meant to: it
// continues at "next" until an answer has none. It returns the IDs it was
// shown, and fails the case when a page holds more than the limit or a
// position does not move on.
func walk(t *testing.T, agent *Agent, opts client.ProcessPageOptions) []string {
	t.Helper()
	var ids []string
	for {
		page := pageOf(t, agent, opts)
		if len(page.Processes) > opts.Limit {
			t.Fatalf("a page holds %d processes, more than the limit of %d", len(page.Processes), opts.Limit)
		}
		ids = append(ids, idsOf(page.Processes)...)
		if page.Next == "" {
			return ids
		}
		if page.Next <= opts.After || (len(ids) > 0 && page.Next < ids[len(ids)-1]) {
			t.Fatalf("the page after %q continues at %q, which is not past what it showed (%v)", opts.After, page.Next, ids)
		}
		opts.After = page.Next
	}
}

// A list is answered in pages, so that what one request costs the agent
// does not grow with everything the machine has run: a page holds at most
// "limit" processes, and "next" is where the following page starts.
func TestProcessListComesInPages(t *testing.T) {
	covers(t, "PROC-2", "ADR 0039")
	t.Parallel()
	agent := startAgent(t)
	halves := []string{"even", "odd"}
	var ids []string
	for i := range 5 {
		p := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0"), Labels: map[string]string{"half": halves[i%2]}})
		ids = append(ids, p.ID)
	}
	for _, id := range ids {
		waitFinished(t, agent, id)
	}

	// Page by page, each one continuing where the one before it ended.
	first := pageOf(t, agent, client.ProcessPageOptions{Limit: 2})
	requireIDs(t, "the first page", idsOf(first.Processes), ids[0], ids[1])
	if first.Next != ids[1] {
		t.Errorf("the first page continues at %q, want the last process it shows, %s", first.Next, ids[1])
	}
	second := pageOf(t, agent, client.ProcessPageOptions{Limit: 2, After: first.Next})
	requireIDs(t, "the second page", idsOf(second.Processes), ids[2], ids[3])
	last := pageOf(t, agent, client.ProcessPageOptions{Limit: 2, After: second.Next})
	requireIDs(t, "the last page", idsOf(last.Processes), ids[4])
	if last.Next != "" {
		t.Errorf("the last page continues at %q, want no next page", last.Next)
	}

	// A page that takes exactly what is left is the last one: the agent
	// names a next page only when directories remain to visit.
	exact := pageOf(t, agent, client.ProcessPageOptions{Limit: 5})
	requireIDs(t, "a page of exactly all", idsOf(exact.Processes), ids...)
	if exact.Next != "" {
		t.Errorf("a page that holds every process continues at %q, want no next page", exact.Next)
	}
	// A request that names no limit gets the agent's own, which is far
	// above five.
	unlimited := pageOf(t, agent, client.ProcessPageOptions{})
	requireIDs(t, "a page without a limit", idsOf(unlimited.Processes), ids...)

	// A filter and pages together: every process the filter selects is
	// shown once, in order, however the pages fall.
	even := walk(t, agent, client.ProcessPageOptions{Limit: 1, Filter: client.ProcessFilter{Labels: map[string]string{"half": "even"}}})
	requireIDs(t, "the even half, one a page", even, ids[0], ids[2], ids[4])

	// A position is a process ID, whether or not the agent has such a
	// process.
	requireIDs(t, "after the last process", idsOf(pageOf(t, agent, client.ProcessPageOptions{After: ids[4]}).Processes))
	requireIDs(t, "after an ID before all others",
		idsOf(pageOf(t, agent, client.ProcessPageOptions{After: "00000000000000000000000000"}).Processes), ids...)
	requireIDs(t, "after an ID past all others",
		idsOf(pageOf(t, agent, client.ProcessPageOptions{After: "7ZZZZZZZZZZZZZZZZZZZZZZZZZ"}).Processes))

	// The client's call for everything goes through the pages itself.
	requireIDs(t, "every process", list(t, agent, client.ProcessFilter{}), ids...)
}

// A walk through the pages goes on correctly while the list changes under
// it: the position of a process that was removed is still a position, and
// a process that is accepted during the walk comes last and is shown.
func TestProcessListChangesDuringAWalk(t *testing.T) {
	covers(t, "PROC-2", "ADR 0039", "ADR 0030")
	t.Parallel()
	agent := startAgent(t)
	var ids []string
	for range 4 {
		ids = append(ids, startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")}).ID)
	}
	for _, id := range ids {
		waitFinished(t, agent, id)
	}

	first := pageOf(t, agent, client.ProcessPageOptions{Limit: 2})
	requireIDs(t, "the first page", idsOf(first.Processes), ids[0], ids[1])
	// The process the position names is removed, one that the walk has not
	// reached is removed, and a new one is accepted.
	for _, id := range []string{ids[1], ids[2]} {
		if err := agent.Client.DeleteProcess(context.Background(), id); err != nil {
			t.Fatalf("removing process %s: %v", id, err)
		}
	}
	late := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")})
	waitFinished(t, agent, late.ID)

	rest := walk(t, agent, client.ProcessPageOptions{Limit: 2, After: first.Next})
	requireIDs(t, "the rest of the walk", rest, ids[3], late.ID)
}

// A limit or a position that is not one is refused as a wrong request. It
// is not read as "no limit": that would hand the whole list to a client
// that mistyped.
func TestProcessListRefusesAWrongLimitOrPosition(t *testing.T) {
	covers(t, "ADR 0039", "ADR 0012")
	t.Parallel()
	agent := startAgent(t)
	started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")})
	waitFinished(t, agent, started.ID)

	queries := map[string]string{
		"a limit of zero":    "limit=0",
		"a limit below zero": "limit=-1",
		// One above what the client package takes for the largest: the two
		// numbers are kept in step by this case and the one at the end.
		"a limit above the largest": "limit=" + strconv.Itoa(client.MaxProcessPageLimit+1),
		"a limit that is no number": "limit=all",
		"a limit with a fraction":   "limit=1.5",
		"an empty limit":            "limit=",
		"two limits":                "limit=1&limit=2",
		"a position that is no ID":  "after=first",
		"a position in lower case":  "after=" + strings.ToLower(started.ID),
		"a position that is longer": "after=" + started.ID + "0",
		"an empty position":         "after=",
		"two positions":             "after=" + started.ID + "&after=" + started.ID,
	}
	for name, query := range queries {
		t.Run(name, func(t *testing.T) {
			status, code := sendRaw(t, agent, http.MethodGet, "/v1/processes?"+query, "")
			if status != http.StatusBadRequest || code != "invalid_request" {
				t.Errorf("got status %d with the code %q, want 400 with invalid_request", status, code)
			}
		})
	}
	// The largest limit is accepted.
	requireIDs(t, "the largest limit", idsOf(pageOf(t, agent, client.ProcessPageOptions{Limit: client.MaxProcessPageLimit}).Processes), started.ID)
	if found := errorsInLog(t, agent); len(found) != 0 {
		t.Errorf("the agent logged errors for requests that are wrong: %v", found)
	}
}

// A process that the agent has no record of is reported as such, with a
// code of its own, so that a client can tell it from a mistyped path.
func TestUnknownProcess(t *testing.T) {
	covers(t, "PROC-2", "ADR 0012")
	t.Parallel()
	agent := startAgent(t)
	ids := map[string]string{
		"well-formed": "01M98HPQ42SGQHTF9182MKA04J",
		"malformed":   "no-such-process",
		"lower case":  "01m98hpq42sgqhtf9182mka04j",
		"too long":    "01M98HPQ42SGQHTF9182MKA04J0",
	}
	for name, id := range ids {
		t.Run(name, func(t *testing.T) {
			_, err := agent.Client.Process(context.Background(), id, client.ProcessOptions{})
			requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
			_, err = agent.Client.Process(context.Background(), id, client.ProcessOptions{Wait: true})
			requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
			_, err = agent.Client.ProcessOutput(context.Background(), id, client.Stdout, client.OutputOptions{})
			requireErrorCode(t, err, http.StatusNotFound, "process_not_found")
		})
	}
}

// A record count alone cannot bound a page. Two accepted labels can
// exceed 16 MiB together, and even one can cross it with the process fields.
func TestProcessPageByteBudget(t *testing.T) {
	covers(t, "PROC-2", "ADR 0039")
	// Keep the large responses out of the parallel cases.
	agent := startAgent(t)
	req := client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0"), Labels: map[string]string{"x": ""}}
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	start := func(size int) string {
		t.Helper()
		req.Labels["x"] = strings.Repeat("a", size)
		p, created, err := agent.Client.StartProcess(t.Context(), req, client.ProcessOptions{Wait: true})
		if err != nil || !created {
			t.Fatalf("starting with %d label bytes: created %v, %v", size, created, err)
		}
		requireExited(t, p, 0)
		return p.ID
	}
	a, b := start(9<<20), start(9<<20)
	first := pageOf(t, agent, client.ProcessPageOptions{Limit: 2})
	requireIDs(t, "first page", idsOf(first.Processes), a)
	if first.Next != a {
		t.Fatalf("next = %q, want %q", first.Next, a)
	}

	// Leave just enough room for the request envelope, so the result
	// exceeds 16 MiB. The following small process needs its own page.
	size := (16 << 20) - len(encoded)
	large := start(size)
	last := start(1)
	single := pageOf(t, agent, client.ProcessPageOptions{After: b})
	requireIDs(t, "oversized process", idsOf(single.Processes), large)
	if single.Next != large || len(single.Processes) != 1 || len(single.Processes[0].Labels["x"]) != size {
		t.Fatal("oversized process lost its continuation or label")
	}
	requireIDs(t, "all pages", list(t, agent, client.ProcessFilter{}), a, b, large, last)
}
