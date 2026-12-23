package acceptance

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// The agent reports the mode in which the case asked it to serve.
func TestAgentDescribesItself(t *testing.T) {
	covers(t, "SEC-1", "SEC-2", "SEC-5", "OPS-7", "PLAT-1", "ADR 0012", "ADR 0022")
	t.Parallel()
	bothModes(t, agentDescribesItself)
}

func agentDescribesItself(t *testing.T, mode agentMode) {
	before := time.Now().Add(-time.Second)
	agent := mode.start(t)

	info, err := agent.Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Version == "" {
		t.Error("version is empty")
	}
	// The suite builds the agent for the machine it runs on.
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Errorf("os/arch = %s/%s, want %s/%s", info.OS, info.Arch, runtime.GOOS, runtime.GOARCH)
	}
	if info.DeveloperMode != mode.developer() {
		t.Errorf("developer_mode = %t, want %t", info.DeveloperMode, mode.developer())
	}
	if info.StartedAt.Before(before) || info.StartedAt.After(time.Now().Add(time.Second)) {
		t.Errorf("started_at = %s, want a time during this case", info.StartedAt)
	}
	if info.StartedAt.Location() != time.UTC {
		t.Errorf("started_at = %s, want it in UTC", info.StartedAt)
	}

	again, err := agent.Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !again.StartedAt.Equal(info.StartedAt) {
		t.Errorf("started_at changed between two requests: %s, then %s", info.StartedAt, again.StartedAt)
	}
}

// TestAgentInstance distinguishes serving lifetimes on one boot with retained state.
func TestAgentInstance(t *testing.T) {
	covers(t, "OPS-8", "REL-4", "PLAT-4", "ADR 0053")
	t.Parallel()
	bothModes(t, func(t *testing.T, mode agentMode) {
		config := inConfigDir(t.TempDir())
		seen := map[string]bool{}
		for _, bootMode := range []string{client.BootModeNormal, client.BootModeNormal, client.BootModeRecovery} {
			a := mode.start(t, config, withSetting("boot_mode", bootMode))
			info, err := a.Client.Agent(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if info.BootMode != bootMode || info.InstanceID == "" || seen[info.InstanceID] {
				t.Fatalf("expected fresh instance in %s, got %+v", bootMode, info)
			}
			seen[info.InstanceID] = true
			a.HTTP.CloseIdleConnections()
			again, err := a.Client.Agent(t.Context())
			if err != nil || again.InstanceID != info.InstanceID {
				t.Fatalf("instance %q changed on reconnect: %+v (%v)", info.InstanceID, again, err)
			}
			a.Stop()
		}
	})
}

// The agent reports which session of the operating system it runs in and
// the boot mode. The identity is the same for every agent on the machine
// until the system is restarted.
func TestAgentReportsTheBoot(t *testing.T) {
	covers(t, "ADR 0023")
	t.Parallel()
	first, err := startAgent(t).Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The identity starts with the operating system's name, so that those
	// of two operating systems on one machine never match.
	if session, found := strings.CutPrefix(first.BootID, runtime.GOOS+":"); !found || session == "" {
		t.Errorf("boot_id = %q, want %q followed by a value", first.BootID, runtime.GOOS+":")
	}
	// The machines that run the suite are started normally.
	if first.BootMode != client.BootModeNormal {
		t.Errorf("boot_mode = %q, want %q", first.BootMode, client.BootModeNormal)
	}
	second, err := startAgent(t).Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.BootID != first.BootID {
		t.Errorf("two agents on one machine report the boot identities %q and %q, want the same", first.BootID, second.BootID)
	}
}

// The configuration file can state the boot mode, which is how a recovery
// environment is marked, and in developer mode the boot identity.
func TestBootModeAndIdentityFromTheConfiguration(t *testing.T) {
	covers(t, "ADR 0023", "ADR 0015", "OPS-7")
	t.Parallel()
	agent := startAgent(t, withSetting("boot_mode", "recovery"), simulatedBoot("a-simulated-boot"))
	info, err := agent.Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.BootMode != client.BootModeRecovery || info.BootID != "a-simulated-boot" {
		t.Errorf("boot_mode = %q and boot_id = %q, want the values of the configuration file", info.BootMode, info.BootID)
	}
}

// Every error has the HTTP status plus {"error": {"code", "message"}}.
func TestErrorsUseTheDocumentedFormat(t *testing.T) {
	covers(t, "ADR 0012")
	t.Parallel()
	bothModes(t, errorsUseTheDocumentedFormat)
}

func errorsUseTheDocumentedFormat(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	cases := map[string]struct {
		method, path string
		status       int
		code         string
	}{
		"unknown path": {http.MethodGet, "/v1/no-such-endpoint", http.StatusNotFound, "not_found"},
		"outside v1":   {http.MethodGet, "/", http.StatusNotFound, "not_found"},
		"wrong method": {http.MethodDelete, "/v1/agent", http.StatusMethodNotAllowed, "method_not_allowed"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			request, err := http.NewRequest(tc.method, agent.BaseURL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := agent.HTTP.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			var parsed struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(body, &parsed); err != nil {
				t.Fatalf("body %q is not JSON: %v", body, err)
			}
			if response.StatusCode != tc.status || parsed.Error.Code != tc.code {
				t.Errorf("got status %d with code %q, want %d with %q", response.StatusCode, parsed.Error.Code, tc.status, tc.code)
			}
			if parsed.Error.Message == "" {
				t.Error("error.message is empty")
			}
			if got := response.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
		})
	}
}

// A controller can inspect command defaults before it stages any work.
func TestAgentStartupContext(t *testing.T) {
	covers(t, "OPS-8", "PRIV-1", "ADR 0050")
	t.Parallel()
	agent := startAgent(t)
	info, err := agent.Client.Agent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.OSVersion == "" || (runtime.GOOS == "linux") != (info.OSDistribution != "") {
		t.Errorf("unexpected release for %s: distribution %q version %q", info.OS, info.OSDistribution, info.OSVersion)
	}
	if !filepath.IsAbs(info.StateDir) || !sameFile(t, info.StateDir, agent.StateDir) {
		t.Errorf("state_dir = %q, want %q", info.StateDir, agent.StateDir)
	}
	for _, cwd := range []string{"", t.TempDir()} {
		started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: []string{helperBinary, "context"}, Cwd: cwd})
		requireExited(t, waitFinished(t, agent, started.ID), 0)
		var child struct {
			User     string
			Elevated bool
			Cwd      string
			TempDir  string `json:"temp_dir"`
		}
		stdout := readOutput(t, agent, started.ID, client.Stdout, client.OutputOptions{})
		if err := json.Unmarshal([]byte(stdout), &child); err != nil {
			t.Fatal(err)
		}
		if info.User == "" || info.User != child.User {
			t.Errorf("user = %q, child sees %q", info.User, child.User)
		}
		if info.Elevated == nil || *info.Elevated != child.Elevated {
			t.Errorf("missing or incorrect elevation, child sees %t", child.Elevated)
		}
		if cwd == "" && (!filepath.IsAbs(info.TempDir) || !sameFile(t, info.TempDir, child.TempDir)) {
			t.Errorf("temp_dir = %q, child sees %q", info.TempDir, child.TempDir)
		}
		wantCwd := cmp.Or(cwd, info.Cwd)
		if !filepath.IsAbs(wantCwd) || !sameFile(t, wantCwd, child.Cwd) {
			t.Errorf("child working directory = %q, want %q", child.Cwd, wantCwd)
		}
	}
	again, err := agent.Client.Agent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(info, again) {
		t.Error("startup context changed after running commands")
	}
}
