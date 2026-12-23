package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/tracker"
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
		ids = append(ids, api.start(testStartBody).ID)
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

// processListBody is the body of GET /v1/processes.
type processListBody struct {
	Processes []processBody `json:"processes"`
	// Next is left out of the last page rather than sent empty: its
	// absence is what ends the list (ADR 0039).
	Next string `json:"next,omitempty"`
}

func TestPageBudgetIncludesContinuationAndNewline(t *testing.T) {
	server := newTestAPI(t)
	first := server.start(`{"expected_instance_id":"instance-a","argv":["a"],"labels":{"x":"<&>"}}`)
	second := server.start(`{"expected_instance_id":"instance-a","argv":["b"]}`)
	server.start(`{"expected_instance_id":"instance-a","argv":["c"]}`)
	raw, _ := server.list("limit=2")
	if !strings.Contains(raw, "<&>") || !strings.HasSuffix(raw, "\n") {
		t.Fatal("page escapes HTML or lacks newline")
	}
	tr, err := tracker.New(tracker.Options{InstanceID: testInfo.InstanceID, Store: process.NewStore(server.root), Log: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	a := api{processes: tr, log: slog.Default()}
	for _, budget := range []int{len(raw), len(raw) - 1} {
		w := httptest.NewRecorder()
		a.writeProcessPage(w, tracker.Filter{}, "", 2, budget)
		var page processListBody
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if budget == len(raw) {
			if w.Body.String() != raw || page.Next != second.ID {
				t.Error("an exact fit should keep both records")
			}
		} else if len(page.Processes) != 1 || page.Next != first.ID {
			t.Errorf("with one byte less got %d records, next %q", len(page.Processes), page.Next)
		}
	}
}

func TestProcessResponseOverCeiling(t *testing.T) {
	a := api{log: slog.Default()}
	w := httptest.NewRecorder()
	a.sendProcessJSON(w, http.StatusOK, make([]byte, (50<<20)+1))
	if message := requireError(t, "oversized process", w, http.StatusInternalServerError, "internal"); !strings.Contains(message, "50 MiB") {
		t.Errorf("missing size diagnostic: %s", message)
	}
}

func TestProcessDiagnosticPresentation(t *testing.T) {
	server := newTestAPI(t)
	p := server.start(`{"expected_instance_id":"instance-a","argv":["<&>"]}`)
	dir := process.NewStore(server.root).Dir(p.ID)
	for _, detail := range []string{strings.Repeat("a", 64<<10), "prefix" + strings.Repeat("文", 30000) + "suffix"} {
		if err := dir.WriteVerdict(process.Verdict{Outcome: process.OutcomeStartFailed, Detail: detail, Time: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			path := "/v1/processes/" + p.ID
			if method == http.MethodPost {
				path += "/stop"
			}
			resp := server.do(method, path, "")
			if !strings.Contains(resp.Body.String(), "<&>") {
				t.Errorf("%s escaped HTML", method)
			}
			got := decodeProcess(t, resp).Detail
			if len(detail) <= 64<<10 {
				if got != detail {
					t.Errorf("%s changed an exact fit", method)
				}
			} else if len(got) > 64<<10 || !strings.HasPrefix(got, "prefix") || !strings.HasSuffix(got, "suffix") || !strings.Contains(got, "omitted") || strings.ContainsRune(got, '\uFFFD') {
				t.Errorf("%s damaged diagnostic, %d bytes", method, len(got))
			}
		}
		stored, err := dir.Load()
		if err != nil || stored.Detail != detail {
			t.Fatalf("stored detail changed: %v", err)
		}
	}
}
