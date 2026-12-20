package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Omitting a known false would tell the controller that elevation is unknown.
func TestAgentReportsFalseElevation(t *testing.T) {
	info := testInfo
	info.Elevated = new(bool)
	w := httptest.NewRecorder()
	NewHandler(info, nil, nil).ServeHTTP(w, httptest.NewRequest("GET", "/v1/agent", nil))
	if !strings.Contains(w.Body.String(), `"elevated":false`) {
		t.Errorf("missing false elevation in %s", w.Body)
	}
}
