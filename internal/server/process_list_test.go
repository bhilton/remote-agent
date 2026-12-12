package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// list asks for a page of the list and returns its body as sent and as
// read.
func (a *testAPI) list(query string) (raw string, page processListBody) {
	a.t.Helper()
	response := a.do(http.MethodGet, "/v1/processes?"+query, "")
	if response.Code != http.StatusOK {
		a.t.Fatalf("listing with %q: status %d, body %s", query, response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		a.t.Fatalf("the body %s is not a list: %v", response.Body, err)
	}
	return response.Body.String(), page
}

// A request that names no limit gets a page of 100 and where to go on; a
// client that does not follow the pages is not handed everything.
func TestProcessListDefaultsToAPageOf100(t *testing.T) {
	api := newTestAPI(t)
	// One more than a page, and no more: each process costs writes that are
	// forced to disk.
	ids := make([]string, 0, defaultListLimit+1)
	for range defaultListLimit + 1 {
		ids = append(ids, api.start(`{"argv":["prog"]}`).ID)
	}

	_, page := api.list("")
	if len(page.Processes) != 100 || page.Processes[0].ID != ids[0] || page.Next != ids[99] {
		t.Errorf("without a limit the page holds %d processes and continues at %q, want 100 and %s", len(page.Processes), page.Next, ids[99])
	}
	raw, page := api.list("limit=1000")
	if len(page.Processes) != len(ids) {
		t.Errorf("with the largest limit the page holds %d processes, want all %d", len(page.Processes), len(ids))
	}
	// The last page says so by leaving next out, not by sending it empty.
	if strings.Contains(raw, `"next"`) {
		t.Errorf("the last page names a next page: %s", raw)
	}
	raw, _ = api.list("after=" + ids[len(ids)-1])
	if !strings.Contains(raw, `"processes":[]`) || strings.Contains(raw, `"next"`) {
		t.Errorf("the page after the last process is %s, want an empty list and no next page", raw)
	}
}
