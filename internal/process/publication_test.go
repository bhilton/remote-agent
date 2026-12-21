package process

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/buildinfo"
)

// Even an empty published directory may be evidence of an accepted request.
// A staging directory may belong to a writer whose preparation has not finished.
func TestCreatePreservesExistingDirectories(t *testing.T) {
	for _, suffix := range []string{"", ".creating"} {
		t.Run("existing"+suffix, func(t *testing.T) {
			store := NewStore(t.TempDir())
			existing := filepath.Join(store.root, testID+suffix)
			if err := os.Mkdir(existing, 0700); err != nil {
				t.Fatal(err)
			}
			request := Request{Script: "echo ok"}
			if err := request.Normalize(); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Create(testID, &request, acceptedAt, ""); err == nil {
				t.Error("published over an existing directory")
			}
			if entries, err := os.ReadDir(existing); err != nil || len(entries) != 0 {
				t.Errorf("changed existing directory: %v, %v", entries, err)
			}
			if entries, err := os.ReadDir(store.root); err != nil || len(entries) != 1 {
				t.Errorf("unexpected directories: %v, %v", entries, err)
			}
		})
	}
}

func TestRequestIdentity(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	path := dir.requestFile()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const anonymous = `"request_id":""`
	if !strings.Contains(string(data), anonymous) {
		t.Fatal("anonymous request must include an explicit empty ID")
	}
	for _, tc := range []struct{ name, old, replacement string }{
		{"missing", anonymous, `"unknown":""`},
		{"null", anonymous, `"request_id":null`},
		{"wrong type", anonymous, `"request_id":9`},
		{"too long", anonymous, `"request_id":"` + strings.Repeat("x", 129) + `"`},
		{"duplicate", anonymous, `"request_id":"x","request_id":"y"`},
		{"mismatch", testID, "01ARYZ6S410000000000000001"},
		{"unsupported", `"format":2`, `"format":1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			altered := strings.Replace(string(data), tc.old, tc.replacement, 1)
			if err := os.WriteFile(path, []byte(altered), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := dir.ReadRequest(); got != nil || err == nil || errors.Is(err, ErrNotFound) {
				t.Errorf("got %+v, %v; want unresolved request", got, err)
			}
		})
	}
}

// Withdrawal can race an earlier reader that still intends to write. A
// late write must not turn a removed process into a damaged publication.
func TestLateWritesCannotRecreateWithdrawnProcess(t *testing.T) {
	for _, operation := range []string{"stop", "verdict"} {
		t.Run(operation, func(t *testing.T) {
			store, dir := created(t, Request{Argv: []string{"prog"}})
			if _, err := store.Withdraw(testID); err != nil {
				t.Fatal(err)
			}
			switch operation {
			case "stop":
				if err := dir.RequestStop(stopAt); !errors.Is(err, ErrNotFound) {
					t.Errorf("late stop: %v, want ErrNotFound", err)
				}
			case "verdict":
				if err := dir.WriteVerdict(Verdict{Time: finishedAt, Outcome: OutcomeInterrupted}); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("late verdict: %v, want absent parent", err)
				}
			}
			if _, err := os.Stat(string(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("withdrawn directory: %v, want absent", err)
			}
		})
	}
}

func TestRequestStopWithExistingControlDirectory(t *testing.T) {
	_, dir := created(t, Request{Argv: []string{"prog"}})
	if err := os.Mkdir(filepath.Dir(dir.stopFile()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := dir.RequestStop(stopAt); err != nil {
		t.Fatal(err)
	}
	if !dir.StopRequested() {
		t.Error("no stop request")
	}
}

func TestPublishRunnerVersion(t *testing.T) {
	for _, request := range []Request{{Argv: []string{"prog"}}, {Script: "echo ok"}} {
		_, dir := created(t, request)
		record, err := dir.ReadRequest()
		if err != nil {
			t.Fatal(err)
		}
		if record.RunnerVersion != buildinfo.Version {
			t.Errorf("runner version %q, want %q", record.RunnerVersion, buildinfo.Version)
		}
		if _, err := os.Stat(dir.runnerFile()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected journal at publication: %v", err)
		}
	}
}

func TestEmptyRunnerVersionPreventsPublication(t *testing.T) {
	version := buildinfo.Version
	defer func() { buildinfo.Version = version }()
	buildinfo.Version = ""
	store := NewStore(t.TempDir())
	request := Request{Argv: []string{"prog"}}
	if err := request.Normalize(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(testID, &request, acceptedAt, ""); err == nil {
		t.Error("accepted empty version")
	}
	if ids, err := store.IDs(); err != nil || len(ids) != 0 {
		t.Errorf("published %v (%v)", ids, err)
	}
}
