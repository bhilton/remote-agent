package acceptance

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// TestStartInstance checks that a refusal leaves the request ID free and that
// a replacement can recover accepted work without authorizing a new launch.
func TestStartInstance(t *testing.T) {
	covers(t, "PROC-2", "OPS-8", "REL-4", "ADR 0053")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		config := inConfigDir(t.TempDir())
		a := mode.start(t, config)
		for _, field := range []string{"", `"expected_instance_id":null,`, `"expected_instance_id":"",`, `"expected_instance_id":42,`} {
			body := `{` + field + `"argv":["unused"]}`
			if status, code := sendRaw(t, a, http.MethodPost, "/v1/processes", body); status != 400 || code != "invalid_request" {
				t.Fatalf("%s: got %d %s", body, status, code)
			}
		}

		request := client.StartRequest{ExpectedInstanceID: "another-instance", Argv: steps("exit:4")}
		for _, id := range []string{"", "guarded"} {
			request.RequestID = id
			_, _, err := a.Client.StartProcess(t.Context(), request, client.ProcessOptions{})
			requireErrorCode(t, err, http.StatusConflict, "agent_instance_changed")
		}
		requireNoProcessRecords(t, a)
		request.ExpectedInstanceID = a.InstanceID
		first := startProcess(t, a, request)
		requireExited(t, waitFinished(t, a, first.ID), 4)
		a.Stop()

		replacement := mode.start(t, config)
		requireRepeat(t, replacement, request, first.ID)
		// Omission changes the fingerprint. Explicit null or empty values
		// must fail validation even when the request ID is known.
		argv, err := json.Marshal(request.Argv)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"", `"expected_instance_id":null,`, `"expected_instance_id":"",`} {
			body := `{` + field + `"request_id":"guarded","argv":` + string(argv) + `}`
			want, wantCode := 400, "invalid_request"
			if field == "" {
				want, wantCode = 409, "request_id_reused"
			}
			if status, code := sendRaw(t, replacement, http.MethodPost, "/v1/processes", body); status != want || code != wantCode {
				t.Fatalf("%s: got %d %s", body, status, code)
			}
		}
		request.ExpectedInstanceID = replacement.InstanceID
		_, _, err = replacement.Client.StartProcess(t.Context(), request, client.ProcessOptions{})
		requireErrorCode(t, err, http.StatusConflict, "request_id_reused")
	})
}
