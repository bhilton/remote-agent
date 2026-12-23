package acceptance

import (
	"context"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// assertRefused checks that the agent exited with a failure, explained
// itself on stderr and never wrote into its state location.
func assertRefused(t *testing.T, exitCode int, stderr, wantMessage, stateDir string) {
	t.Helper()
	if exitCode != 1 {
		t.Errorf("exit code = %d, want 1; stderr:\n%s", exitCode, stderr)
	}
	if !strings.Contains(stderr, wantMessage) {
		t.Errorf("stderr does not contain %q:\n%s", wantMessage, stderr)
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Errorf("the state location %s exists although the agent refused to start (stat error: %v)", stateDir, err)
	}
}

// Omitting credentials must never enable plain HTTP implicitly.
func TestRefusesToStartWithoutTLSCredentials(t *testing.T) {
	covers(t, "SEC-1", "SEC-8")
	t.Parallel()
	configPath, stateDir := writeConfig(t)
	exitCode, stderr := runToExit(t, "serve", "--config", configPath)
	assertRefused(t, exitCode, stderr, "mutual TLS is not configured", stateDir)
}

// Developer settings in the file cannot reach an agent that was started
// without --dev: their presence alone stops it.
func TestDeveloperSettingsNeedDeveloperMode(t *testing.T) {
	covers(t, "SEC-8", "ADR 0019")
	t.Parallel()
	configPath, stateDir := writeConfig(t, withSetting("developer", map[string]any{"allow_non_loopback": true}))
	exitCode, stderr := runToExit(t, "serve", "--config", configPath)
	assertRefused(t, exitCode, stderr, `"developer" settings are only allowed with --dev`, stateDir)
}

// Developer mode serves without authentication, so it refuses an address
// that other machines can reach.
func TestDeveloperModeRefusesNonLoopbackAddress(t *testing.T) {
	covers(t, "SEC-3", "ADR 0002")
	t.Parallel()
	for name, listen := range map[string]string{
		"every interface":  ":0",
		"unspecified ipv4": "0.0.0.0:0",
		"routable address": "192.0.2.1:0",
	} {
		t.Run(name, func(t *testing.T) {
			configPath, stateDir := writeConfig(t, withSetting("listen", listen))
			exitCode, stderr := runToExit(t, "serve", "--config", configPath, "--dev")
			assertRefused(t, exitCode, stderr, "is not a loopback address", stateDir)
		})
	}
}

// The second, explicit setting lets a developer mode agent listen on every
// interface.
func TestDeveloperModeAllowsNonLoopbackAddressWhenAskedTo(t *testing.T) {
	covers(t, "SEC-3", "ADR 0002")
	if testing.Short() {
		// An agent that listens on every interface makes the firewall of
		// a desktop operating system ask the person at the keyboard.
		t.Skip("listens on every interface; skipped with -short")
	}
	t.Parallel()
	agent := startAgent(t,
		withSetting("listen", "0.0.0.0:0"),
		withSetting("developer", map[string]any{"allow_non_loopback": true}),
	)
	// Go binds an unspecified address on every interface, IPv4 and IPv6, and
	// reports it as "[::]" where the system has IPv6.
	bound, err := netip.ParseAddrPort(agent.Listen.Address)
	if err != nil || !bound.Addr().IsUnspecified() {
		t.Errorf("listen.json address = %q, want the unspecified address (parse error: %v)", agent.Listen.Address, err)
	}
	if _, err := agent.Client.Agent(context.Background()); err != nil {
		t.Error(err)
	}
}

// An invalid value stops the agent from starting, with a message on stderr
// that names the setting.
func TestInvalidConfigurationStopsTheStart(t *testing.T) {
	covers(t, "OPS-7", "ADR 0019")
	t.Parallel()
	cases := map[string]struct {
		option setupOption
		want   string
	}{
		"listen without port": {withSetting("listen", "127.0.0.1"), "listen:"},
		"listen host name":    {withSetting("listen", "localhost:0"), "listen:"},
		"empty state_dir":     {withSetting("state_dir", ""), "state_dir:"},
		"unknown log level":   {withSetting("log", map[string]any{"level": "loud"}), "log.level:"},
		"wrong type":          {withSetting("log", map[string]any{"level": 1}), "log.level:"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			configPath, _ := writeConfig(t, tc.option)
			exitCode, stderr := runToExit(t, "serve", "--config", configPath, "--dev")
			// The state location is not checked here: with an invalid
			// state_dir there is no location to look at.
			if exitCode != 1 || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit code = %d, want 1 and %q on stderr; stderr:\n%s", exitCode, tc.want, stderr)
			}
		})
	}
}

func TestUnreadableConfigurationStopsTheStart(t *testing.T) {
	covers(t, "OPS-7", "ADR 0019")
	t.Parallel()
	dir := t.TempDir()
	notJSON := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(notJSON, []byte(`{"listen": `), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing file": filepath.Join(dir, "absent.json"),
		"not JSON":     notJSON,
	} {
		t.Run(name, func(t *testing.T) {
			exitCode, stderr := runToExit(t, "serve", "--config", path, "--dev")
			if exitCode != 1 || !strings.Contains(stderr, "configuration file") {
				t.Errorf("exit code = %d, want 1 and a message about the configuration file; stderr:\n%s", exitCode, stderr)
			}
		})
	}
}

// The configuration file is the only source of settings, and it is named on
// the command line: outside developer mode there is no default to fall back
// to.
func TestConfigOptionIsRequiredWithoutDeveloperMode(t *testing.T) {
	covers(t, "OPS-7", "ADR 0019")
	t.Parallel()
	exitCode, stderr := runToExit(t, "serve")
	if exitCode != 1 || !strings.Contains(stderr, "--config is required") {
		t.Errorf("exit code = %d, want 1 and a message about --config; stderr:\n%s", exitCode, stderr)
	}
}

func TestWrongCommandLineIsAUsageError(t *testing.T) {
	covers(t, "ADR 0019")
	t.Parallel()
	for name, args := range map[string][]string{
		"no command":      {},
		"unknown command": {"run"},
		"unknown option":  {"serve", "--listen", "127.0.0.1:0"},
	} {
		t.Run(name, func(t *testing.T) {
			exitCode, stderr := runToExit(t, args...)
			if exitCode != 2 || !strings.Contains(stderr, `Run "remote-agent --help" for usage.`) {
				t.Errorf("exit code = %d, want 2 and a pointer to --help; stderr:\n%s", exitCode, stderr)
			}
		})
	}
}

// Asking for help is not an error and starts nothing.
func TestHelpExitsWithZero(t *testing.T) {
	covers(t, "ADR 0019")
	t.Parallel()
	for name, args := range map[string][]string{
		"top level": {"--help"},
		"serve":     {"serve", "--help"},
	} {
		t.Run(name, func(t *testing.T) {
			if exitCode, stderr := runToExit(t, args...); exitCode != 0 || stderr != "" {
				t.Errorf("exit code = %d with stderr %q, want 0 and nothing on stderr", exitCode, stderr)
			}
		})
	}
}

// TestContainmentSettings checks the installation policy independently
// of the portable TLS fixtures.
func TestContainmentSettings(t *testing.T) {
	covers(t, "OPS-7", "OPS-8", "PROC-2", "PROC-5", "PROC-6", "PROC-11", "ADR 0051")
	t.Parallel()
	setting := func(name string) setupOption { return withSetting("processes", map[string]any{"containment": name}) }
	invalid := "unknown"
	if runtime.GOOS != "linux" {
		invalid = client.ContainmentProcessGroup
	}
	config, state := writeConfig(t, setting(invalid))
	code, stderr := runToExit(t, "serve", "--dev", "--config", config)
	assertRefused(t, code, stderr, "containment", state)
	if runtime.GOOS != "windows" {
		requireGroupWarning(t, startAgent(t))
	}
	if runtime.GOOS != "linux" {
		return
	}

	s := provision(t)
	cfg := s.config(t)
	a := startWithCredentials(t, cfg, s.settings()...)
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.ProcessContainment != client.ContainmentCgroup || !info.RequestIndexComplete {
		t.Fatalf("normal default: %+v (%v)", info, err)
	}
	req := client.StartRequest{RequestID: "retry", Argv: steps("exit:0")}
	if !info.ProcessContainmentAvailable {
		for _, id := range []string{req.RequestID, ""} {
			_, _, err := a.Client.StartProcess(t.Context(), client.StartRequest{RequestID: id, Argv: req.Argv}, client.ProcessOptions{})
			requireErrorCode(t, err, http.StatusServiceUnavailable, "containment_unavailable")
		}
		if entries, err := os.ReadDir(filepath.Join(a.StateDir, "processes")); (err != nil && !os.IsNotExist(err)) || len(entries) != 0 {
			t.Fatalf("unexpected process records: %v (%v)", entries, err)
		}
	}
	a.Stop()
	repaired := startWithCredentials(t, cfg, append(s.settings(), setting(client.ContainmentProcessGroup))...)
	requireGroupWarning(t, repaired)
	p := startProcess(t, repaired, req)
	requireExited(t, waitFinished(t, repaired, p.ID), 0)
	dev := startAgent(t, setting(client.ContainmentCgroup))
	info, err = dev.Client.Agent(t.Context())
	if err != nil || info.ProcessContainment != client.ContainmentCgroup {
		t.Fatalf("developer override: %+v (%v)", info, err)
	}
}

func requireGroupWarning(t *testing.T, a *Agent) *client.AgentInfo {
	t.Helper()
	info, err := a.Client.Agent(t.Context())
	if err != nil || info.ProcessContainment != client.ContainmentProcessGroup || !info.ProcessContainmentAvailable {
		t.Fatalf("expected available process groups: %+v (%v)", info, err)
	}
	for _, line := range startupLogLines(t, a) {
		msg, _ := line["msg"].(string)
		if line["level"] == "WARN" && strings.Contains(msg, "process group") && strings.Contains(msg, "outlive") && strings.Contains(msg, "leftover") {
			return info
		}
	}
	t.Error("missing warning about descendants changing groups")
	return info
}

// These cases use fresh state, so all log sequences have the same width.
func startupLogLines(t *testing.T, a *Agent) []map[string]any {
	t.Helper()
	dir := filepath.Join(a.StateDir, "agent", "log")
	names := fileNames(t, dir)
	if len(names) == 0 {
		t.Fatal("missing startup log")
	}
	return readLogLines(t, filepath.Join(dir, names[len(names)-1]))
}
