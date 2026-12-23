package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testInfo = AgentInfo{
	Version:                     "1.2.3",
	OS:                          "linux",
	Arch:                        "arm64",
	InstanceID:                  "instance-a",
	StartedAt:                   time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC),
	DeveloperMode:               true,
	RequestIndexComplete:        true,
	ProcessContainment:          "process_group",
	ProcessContainmentAvailable: true,
	ProcessCleanupReady:         true,
	BootID:                      "linux:6f1d",
	BootMode:                    "normal",
}

func TestResponses(t *testing.T) {
	cases := map[string]struct {
		method, path string
		status       int
		allow        string
		body         string
	}{
		"agent": {
			http.MethodGet, "/v1/agent", http.StatusOK, "",
			`{"version":"1.2.3","os":"linux","arch":"arm64","instance_id":"instance-a","started_at":"2026-12-07T10:15:00Z","developer_mode":true,"request_index_complete":true,"process_containment":"process_group","process_containment_available":true,"process_cleanup_ready":true,"boot_id":"linux:6f1d","boot_mode":"normal"}`,
		},
		"wrong method": {
			http.MethodPost, "/v1/agent", http.StatusMethodNotAllowed, "GET",
			`{"error":{"code":"method_not_allowed","message":"POST is not supported on /v1/agent"}}`,
		},
		"unknown path": {
			http.MethodGet, "/v1/nothing", http.StatusNotFound, "",
			`{"error":{"code":"not_found","message":"no such endpoint: /v1/nothing"}}`,
		},
		"path below a known one": {
			http.MethodGet, "/v1/agent/nothing", http.StatusNotFound, "",
			`{"error":{"code":"not_found","message":"no such endpoint: /v1/agent/nothing"}}`,
		},
		"doubled slash": {
			http.MethodGet, "/v1//agent", http.StatusNotFound, "",
			`{"error":{"code":"not_found","message":"no such endpoint: /v1//agent"}}`,
		},
		"trailing slash": {
			http.MethodGet, "/v1/agent/", http.StatusNotFound, "",
			`{"error":{"code":"not_found","message":"no such endpoint: /v1/agent/"}}`,
		},
		"unknown query parameter": {
			http.MethodGet, "/v1/agent?verbose=1", http.StatusBadRequest, "",
			`{"error":{"code":"invalid_request","message":"the query parameter \"verbose\" is not known here"}}`,
		},
		"wrong method on processes": {
			http.MethodPut, "/v1/processes", http.StatusMethodNotAllowed, "GET, POST",
			`{"error":{"code":"method_not_allowed","message":"PUT is not supported on /v1/processes"}}`,
		},
		"root": {
			http.MethodGet, "/", http.StatusNotFound, "",
			`{"error":{"code":"not_found","message":"no such endpoint: /"}}`,
		},
	}
	handler := newTestAPI(t).handler
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
			if recorder.Code != tc.status {
				t.Errorf("status = %d, want %d", recorder.Code, tc.status)
			}
			if got := recorder.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if got := recorder.Header().Get("Allow"); got != tc.allow {
				t.Errorf("Allow = %q, want %q", got, tc.allow)
			}
			if got := strings.TrimSuffix(recorder.Body.String(), "\n"); got != tc.body {
				t.Errorf("body = %s, want %s", got, tc.body)
			}
		})
	}
}
