package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A start request with a request_id is safe to repeat: the repeats return
// the process of the first request and run nothing, also when they arrive
// at the same moment and when the agent was restarted in between.
func TestStartIsSafeToRepeat(t *testing.T) {
	covers(t, "PROC-1", "ADR 0027")
	t.Parallel()
	bothModes(t, startIsSafeToRepeat)
}

func startIsSafeToRepeat(t *testing.T, mode agentMode) {
	configDir := t.TempDir()
	agent := mode.start(t, inConfigDir(configDir))
	marks := filepath.Join(t.TempDir(), "marks")
	request := client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		RequestID:          "3f6b1a52-0000-4000-8000-5d0a2b7c9e11",
		Argv:               steps("mark:"+marks, "exit:4"),
	}

	first := startProcess(t, agent, request)
	if first.RequestID != request.RequestID {
		t.Errorf("the record has request_id %q, want %q", first.RequestID, request.RequestID)
	}
	const repeats = 8
	var group sync.WaitGroup
	for range repeats {
		group.Go(func() { requireRepeat(t, agent, request, first.ID) })
	}
	group.Wait()
	requireExited(t, waitFinished(t, agent, first.ID), 4)
	requireRepeat(t, agent, request, first.ID)

	agent.Stop()
	restarted := mode.start(t, inConfigDir(configDir))
	requireRepeat(t, restarted, request, first.ID)

	if data, err := os.ReadFile(marks); err != nil || strings.Count(string(data), "\n") != 1 {
		t.Errorf("the command left %q (%v), want the mark of exactly one run", data, err)
	}
	if all, err := restarted.Client.Processes(context.Background(), client.ProcessFilter{}); err != nil || len(all) != 1 {
		t.Errorf("the agent lists %d processes (%v), want one", len(all), err)
	}
}

// A crash before publication can leave a complete request in staging.
// That request must neither reserve its ID nor survive startup cleanup.
func TestAbandonedProcessCreation(t *testing.T) {
	covers(t, "PROC-2", "ADR 0027")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir))
	request := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "staged", Argv: steps("exit:4")}
	first := startProcess(t, agent, request)
	requireExited(t, waitFinished(t, agent, first.ID), 4)
	agent.Stop()

	// Reuse only the request bytes to reconstruct the pre-publication state.
	dir := filepath.Join(agent.StateDir, "processes", first.ID)
	staged := dir + ".creating"
	if err := os.Mkdir(staged, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "request.json"), filepath.Join(staged, "request.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	restarted := startAgent(t, inConfigDir(configDir))
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned creation still present: %v", err)
	}
	request.ExpectedInstanceID = restarted.InstanceID
	next := startProcess(t, restarted, request)
	requireExited(t, waitFinished(t, restarted, next.ID), 4)
}

// An invalid execution field cannot erase the request identity at restart.
func TestRetryWithDamagedRequestDetails(t *testing.T) {
	covers(t, "PROC-2", "ADR 0027")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir))
	marks := filepath.Join(t.TempDir(), "marks")
	request := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "retained", Argv: steps("mark:"+marks, "exit:4")}
	first := startProcess(t, agent, request)
	requireExited(t, waitFinished(t, agent, first.ID), 4)
	agent.Stop()

	path := filepath.Join(agent.StateDir, "processes", first.ID, "request.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	record["argv"] = json.RawMessage("42")
	data, err = json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeLocal(t, path, string(data))
	restarted := startAgent(t, inConfigDir(configDir))
	opts := client.ProcessOptions{Wait: true}
	_, _, retryErr := restarted.Client.StartProcess(t.Context(), request, opts)
	requireLocal(t, marks, "run\n")
	requireErrorCode(t, retryErr, http.StatusInternalServerError, "internal")
	request.Argv = steps("exit:5")
	_, _, conflictErr := restarted.Client.StartProcess(t.Context(), request, opts)
	requireErrorCode(t, conflictErr, http.StatusConflict, "request_id_reused")
}

// A journal the agent cannot decode can still belong to a command that ran.
// The request record alone must prevent another launch after restart.
func TestRetryWithUnreadableJournal(t *testing.T) {
	covers(t, "PROC-2", "ADR 0027")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir))
	marks := filepath.Join(t.TempDir(), "marks")
	request := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "retained", Argv: steps("mark:"+marks, "exit:4")}
	first := startProcess(t, agent, request)
	requireExited(t, waitFinished(t, agent, first.ID), 4)
	agent.Stop()

	// Simulate an unsupported complete record. A torn line is ignored.
	journal := filepath.Join(agent.StateDir, "processes", first.ID, "runner.ndjson")
	appendLocal(t, journal, `{"format":3,"event":"extra"}`+"\n")
	restarted := startAgent(t, inConfigDir(configDir))
	// Wait so an accidental second run leaves its mark before we count.
	opts := client.ProcessOptions{Wait: true}
	_, _, retryErr := restarted.Client.StartProcess(t.Context(), request, opts)
	request.Argv = steps("mark:"+marks, "exit:5")
	_, _, conflictErr := restarted.Client.StartProcess(t.Context(), request, opts)

	other := startProcess(t, restarted, client.StartRequest{ExpectedInstanceID: restarted.InstanceID, RequestID: "other", Argv: steps("exit:6")})
	requireExited(t, waitFinished(t, restarted, other.ID), 6)
	requireLocal(t, marks, "run\n")
	requireErrorCode(t, retryErr, http.StatusInternalServerError, "internal")
	if !strings.Contains(retryErr.Error(), "runner.ndjson") {
		t.Errorf("retry error does not identify the unreadable journal: %v", retryErr)
	}
	requireErrorCode(t, conflictErr, http.StatusConflict, "request_id_reused")
}

// requireRepeat sends a request that was sent before and fails the case
// unless the agent answers with the process of the earlier request.
func requireRepeat(t *testing.T, agent *Agent, request client.StartRequest, id string) {
	t.Helper()
	p, created, err := agent.Client.StartProcess(context.Background(), request, client.ProcessOptions{})
	if err != nil {
		t.Errorf("repeating the start: %v", err)
		return
	}
	if created || p.ID != id {
		t.Errorf("the repeat returned process %s (created: %v), want the first process, %s", p.ID, created, id)
	}
}

// A request_id belongs to one request. Using it again for a different
// request is refused, because the client would otherwise be handed a
// process that does something else than it asked for.
func TestRequestIDCannotBeReusedForAnotherRequest(t *testing.T) {
	covers(t, "ADR 0027")
	t.Parallel()
	agent := startAgent(t)
	first := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "one", Argv: steps("exit:0")})
	_, _, err := agent.Client.StartProcess(context.Background(), client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "one", Argv: steps("exit:1")}, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusConflict, "request_id_reused")
	requireExited(t, waitFinished(t, agent, first.ID), 0)

	// Without a request_id every request starts a process of its own.
	same := client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")}
	a, b := startProcess(t, agent, same), startProcess(t, agent, same)
	if a.ID == b.ID {
		t.Errorf("two requests without a request_id returned the same process, %s", a.ID)
	}
	waitFinished(t, agent, a.ID)
	waitFinished(t, agent, b.ID)
}

// A start request that the agent does not fully understand is refused and
// starts nothing. That includes a field the agent does not know: a later
// version's field, such as one that names an interpreter, must not be
// dropped without a word.
func TestInvalidStartRequestsAreRefused(t *testing.T) {
	covers(t, "ADR 0012", "ADR 0027")
	t.Parallel()
	agent := startAgent(t)
	id, err := json.Marshal(agent.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{
		"no command":              `{}`,
		"empty argument list":     `{"argv": []}`,
		"empty program":           `{"argv": [""]}`,
		"empty script":            `{"script": ""}`,
		"two commands":            `{"argv": ["a"], "script": "b"}`,
		"unknown field":           `{"argv": ["a"], "interpreter": "sh"}`,
		"deadline of zero":        `{"argv": ["a"], "timeout_seconds": 0}`,
		"negative deadline":       `{"argv": ["a"], "timeout_seconds": -1}`,
		"deadline too long":       `{"argv": ["a"], "timeout_seconds": 315360001}`,
		"deadline as text":        `{"argv": ["a"], "timeout_seconds": "5"}`,
		"fraction of a second":    `{"argv": ["a"], "timeout_seconds": 1.5}`,
		"negative grace period":   `{"argv": ["a"], "grace_seconds": -1}`,
		"grace period too long":   `{"argv": ["a"], "grace_seconds": 86401}`,
		"unknown leftover policy": `{"argv": ["a"], "leftover_children": "kill"}`,
		"empty leftover policy":   `{"argv": ["a"], "leftover_children": ""}`,
		"wrong type":              `{"argv": "a b"}`,
		"relative directory":      `{"argv": ["a"], "cwd": "relative/path"}`,
		"unknown capture":         `{"argv": ["a"], "capture": {"stdout": "pipe"}}`,
		"stdout into stdout":      `{"argv": ["a"], "capture": {"stdout": "stdout"}}`,
		"variable name with =":    `{"argv": ["a"], "env": {"A=B": "c"}}`,
		"label name with =":       `{"argv": ["a"], "labels": {"a=b": "c"}}`,
		"empty request_id":        `{"argv": ["a"], "request_id": ""}`,
		"not JSON":                `argv=a`,
		"more than one object":    `{"argv": ["a"]} {"argv": ["b"]}`,
		"an array":                `[{"argv": ["a"]}]`,
		"zero byte in the text":   `{"script": "echo a\u0000b"}`,
		"request_id of 129 bytes": `{"argv": ["a"], "request_id": "` + strings.Repeat("x", 129) + `"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			// A missing identity would mask the validation error under test.
			if body == "{}" {
				body = `{"expected_instance_id":` + string(id) + "}"
			} else if strings.HasPrefix(body, "{") {
				body = `{"expected_instance_id":` + string(id) + "," + body[1:]
			}
			status, code := sendRaw(t, agent, http.MethodPost, "/v1/processes", body)
			if status != http.StatusBadRequest || code != "invalid_request" {
				t.Errorf("got status %d with code %q, want 400 with invalid_request", status, code)
			}
		})
	}
	if all, err := agent.Client.Processes(context.Background(), client.ProcessFilter{}); err != nil || len(all) != 0 {
		t.Errorf("the agent lists %d processes (%v) after refusing every request, want none", len(all), err)
	}
}

// A query parameter that an endpoint does not know is refused, so that a
// mistyped one cannot silently change what the request means.
func TestUnknownQueryParametersAreRefused(t *testing.T) {
	covers(t, "ADR 0012", "ADR 0027")
	t.Parallel()
	agent := startAgent(t)
	p := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:0")})
	waitFinished(t, agent, p.ID)
	paths := map[string]string{
		"agent":             "/v1/agent?verbose=true",
		"list":              "/v1/processes?status=running",
		"list, wrong state": "/v1/processes?state=done",
		"list, wrong label": "/v1/processes?label=novalue",
		"get":               "/v1/processes/" + p.ID + "?timeuot=5&wait=finished",
		"wait for what":     "/v1/processes/" + p.ID + "?wait=started",
		"timeout alone":     "/v1/processes/" + p.ID + "?timeout=5",
		"timeout too long":  "/v1/processes/" + p.ID + "?wait=finished&timeout=3601",
		"timeout not whole": "/v1/processes/" + p.ID + "?wait=finished&timeout=1.5",
		"offset negative":   "/v1/processes/" + p.ID + "/stdout?offset=-1",
		"follow maybe":      "/v1/processes/" + p.ID + "/stdout?follow=maybe",
		"output, unknown":   "/v1/processes/" + p.ID + "/stderr?tail=10",
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			status, code := sendRaw(t, agent, http.MethodGet, path, "")
			if status != http.StatusBadRequest || code != "invalid_request" {
				t.Errorf("got status %d with code %q, want 400 with invalid_request", status, code)
			}
		})
	}
}
