//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

const processFixtures = "testdata/processes"

type processFixture struct {
	Revision string            `json:"revision"`
	Version  string            `json:"version"`
	Platform string            `json:"platform"`
	Cases    []retainedProcess `json:"cases"`
}

type retainedProcess struct {
	rawRequest       jsontext.Value
	Name             string              `json:"name"`
	ID               string              `json:"id"`
	Request          client.StartRequest `json:"request"`
	Capture          client.Capture      `json:"capture"`
	GraceSeconds     int64               `json:"grace_seconds"`
	LeftoverChildren string              `json:"leftover_children"`
	Outcome          string              `json:"outcome"`
	FinishedAt       time.Time           `json:"finished_at"`
	ExitCode         *int64              `json:"exit_code,omitempty"`
	Stop             *client.Stop        `json:"stop,omitempty"`
	InterruptReason  string              `json:"interrupt_reason,omitempty"`
	Stdout           string              `json:"stdout,omitempty"`
	Stderr           string              `json:"stderr,omitempty"`
}

// The producer and reader must not change together. Only the explicit
// generation command writes fixtures. Restart and damage use a private copy.
func TestProcessCompatibility(t *testing.T) {
	covers(t, "PROC-2", "REL-2", "REL-4", "OPS-2", "ADR 0021", "ADR 0027", "ADR 0053")
	t.Parallel()
	entries, err := os.ReadDir(processFixtures)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		if entry.IsDir() {
			found = true
			t.Run(entry.Name(), func(t *testing.T) { checkProcessFixture(t, filepath.Join(processFixtures, entry.Name())) })
		}
	}
	if !found {
		t.Fatal("no historical process fixtures")
	}
}

func checkProcessFixture(t *testing.T, dir string) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set processFixture
	if err := json.Unmarshal(data, &set, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if set.Revision == "" || set.Version == "" || set.Platform == "" {
		t.Fatal("missing producer provenance")
	}
	// Preserve the original wire body. The current client always sends
	// expected_instance_id, which would invalidate historical repeats.
	var raw struct {
		Cases []struct {
			Request jsontext.Value `json:"request"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	cases := map[string]retainedProcess{}
	ids := map[string]bool{}
	for i := range set.Cases {
		set.Cases[i].rawRequest = raw.Cases[i].Request
		c := set.Cases[i]
		if c.Name == "" || cases[c.Name].ID != "" || ids[c.ID] || !filepath.IsLocal(c.ID) || filepath.Base(c.ID) != c.ID || c.ID == "." {
			t.Fatalf("invalid or duplicate case %q (%q)", c.Name, c.ID)
		}
		if (c.Name == "anonymous") != (c.Request.RequestID == "") {
			t.Fatalf("unexpected anonymity in %s", c.Name)
		}
		cases[c.Name] = c
		ids[c.ID] = true
	}
	for _, name := range []string{"argv", "script", "options", "failed", "stopped", "interrupted", "anonymous"} {
		if _, ok := cases[name]; !ok {
			t.Fatalf("missing %s case", name)
		}
	}
	config := t.TempDir()
	root := filepath.Join(config, "state", "processes")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(root, os.DirFS(filepath.Join(dir, "processes"))); err != nil {
		t.Fatal(err)
	}
	// Historical records must survive even when the producer is years old.
	launch := func() *Agent {
		return startAgent(t, inConfigDir(config), simulatedBoot("fixture-reader"), withSetting("processes", map[string]any{"max_age_seconds": 0}))
	}
	agent := launch()
	requireRecoveryStatus(t, agent, true)
	for _, c := range set.Cases {
		t.Run(c.Name, func(t *testing.T) { checkRetainedProcess(t, agent, c) })
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != len(set.Cases) {
		t.Fatalf("unexpected process directories %v (%v)", entries, err)
	}
	agent.Stop()

	// Without a stopping event the control file alone supplies the stop time.
	stopped := cases["stopped"]
	omitJournalEvent(t, root, stopped.ID, "stopping")
	argv := cases["argv"]
	// Even with an unreadable journal the original fingerprint reserves the ID.
	appendLocal(t, filepath.Join(root, argv.ID, "runner.ndjson"), `{"format":999,"event":"unknown"}`+"\n")
	restarted := launch()
	requireRecoveryStatus(t, restarted, true)
	checkRetainedProcess(t, restarted, stopped)
	status, code := sendRaw(t, restarted, http.MethodPost, "/v1/processes", string(argv.rawRequest))
	if status != http.StatusInternalServerError || code != "internal" {
		t.Fatalf("damaged fixture replay returned %d %s", status, code)
	}
	requireRetainedConflict(t, restarted, argv.Request.RequestID)
}

func checkRetainedProcess(t *testing.T, a *Agent, c retainedProcess) {
	p, err := a.Client.Process(t.Context(), c.ID, client.ProcessOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := c.Request
	if p.ID != c.ID || p.RequestID != r.RequestID || p.State != client.StateFinished || p.Outcome != c.Outcome ||
		p.FinishedAt == nil || !p.FinishedAt.Equal(c.FinishedAt) || !reflect.DeepEqual(p.ExitCode, c.ExitCode) ||
		!reflect.DeepEqual(p.Stop, c.Stop) || p.InterruptReason != c.InterruptReason {
		t.Fatalf("changed retained outcome: %+v", p)
	}
	// Defaults belong to the producer, even if a later release changes them.
	if !slices.Equal(p.Argv, r.Argv) || !maps.Equal(p.Labels, r.Labels) || p.TimeoutSeconds != r.TimeoutSeconds ||
		p.GraceSeconds != c.GraceSeconds || p.LeftoverChildren != c.LeftoverChildren || p.Capture != c.Capture {
		t.Errorf("changed request: %+v", p)
	}
	if r.Script != "" {
		requireLocal(t, p.ScriptFile, r.Script)
	}
	if c.Capture.Stdout == client.CaptureFile {
		if got := readOutput(t, a, c.ID, client.Stdout, client.OutputOptions{}); got != c.Stdout {
			t.Errorf("stdout = %q, want %q", got, c.Stdout)
		}
	}
	if c.Capture.Stderr == client.CaptureFile {
		if got := readOutput(t, a, c.ID, client.Stderr, client.OutputOptions{}); got != c.Stderr {
			t.Errorf("stderr = %q, want %q", got, c.Stderr)
		}
	}
	if r.RequestID != "" {
		response, err := a.HTTP.Post(a.BaseURL+"/v1/processes", "application/json", bytes.NewReader(c.rawRequest))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var repeat client.Process
		if err := json.UnmarshalRead(response.Body, &repeat); err != nil || response.StatusCode != http.StatusOK || repeat.ID != c.ID {
			t.Fatalf("fixture replay returned %s, ID %q, want original %q (%v)", response.Status, repeat.ID, c.ID, err)
		}
		requireRetainedConflict(t, a, r.RequestID)
	}
}

// omitJournalEvent simulates an event lost before it reached disk in a scratch copy.
func omitJournalEvent(t *testing.T, root, id, event string) {
	t.Helper()
	path := filepath.Join(root, id, "runner.ndjson")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kept bytes.Buffer
	for line := range bytes.Lines(data) {
		var entry struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Event != event {
			kept.Write(line)
		}
	}
	if kept.Len() == len(data) {
		t.Fatalf("missing %s in %s", event, path)
	}
	writeLocal(t, path, kept.String())
}
