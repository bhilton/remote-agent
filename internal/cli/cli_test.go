package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/runner"
)

func TestUsageErrors(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"no command":            {nil, `expected one of "serve", "runner"`},
		"unknown command":       {[]string{"run"}, "unexpected argument run"},
		"unknown option":        {[]string{"serve", "--listen", "x"}, "unknown flag --listen"},
		"option without path":   {[]string{"serve", "--config"}, "--config: expected string value"},
		"extra argument":        {[]string{"serve", "--dev", "extra"}, "unexpected argument extra"},
		"single-dash option":    {[]string{"serve", "-dev"}, "unknown flag -d"},
		"option before command": {[]string{"--dev", "serve"}, "unknown flag --dev"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(context.Background(), tc.args, &stdout, &stderr); code != ExitUsage {
				t.Errorf("exit code = %d, want %d", code, ExitUsage)
			}
			if !strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), `Run "remote-agent --help" for usage.`) {
				t.Errorf("stderr %q does not contain %q and the pointer to --help", stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
		})
	}
}

// Asking for help is not an error: the text goes to stdout, the exit code is
// zero, and the agent is not started.
func TestHelp(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"top level":         {[]string{"--help"}, "serve [flags]"},
		"short option":      {[]string{"-h"}, "serve [flags]"},
		"command":           {[]string{"serve", "--help"}, "--config=PATH"},
		"with other option": {[]string{"serve", "--dev", "--help"}, "--config=PATH"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(context.Background(), tc.args, &stdout, &stderr); code != ExitOK {
				t.Errorf("exit code = %d, want %d", code, ExitOK)
			}
			if !strings.Contains(stdout.String(), tc.want) {
				t.Errorf("stdout %q does not contain %q", stdout.String(), tc.want)
			}
			if strings.Contains(stdout.String(), "containment-probe") {
				t.Error("help exposes internal containment probe")
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want nothing", stderr.String())
			}
		})
	}
}

// Settings never come from the environment (ADR 0019). The parser can read
// options from variables when a field asks for it; this guards against a
// field that does.
func TestOptionsAreNotReadFromTheEnvironment(t *testing.T) {
	for _, name := range []string{"DEV", "REMOTE_AGENT_DEV", "SERVE_DEV", "REMOTE_AGENT_SERVE_DEV"} {
		t.Setenv(name, "true")
	}
	for _, name := range []string{"CONFIG", "REMOTE_AGENT_CONFIG", "SERVE_CONFIG", "REMOTE_AGENT_SERVE_CONFIG"} {
		t.Setenv(name, filepath.Join(t.TempDir(), "from-environment.json"))
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"serve"}, &stdout, &stderr)
	// With neither option taken from the environment, the agent refuses to
	// start for lack of --config.
	if code != ExitFailed || !strings.Contains(stderr.String(), "--config is required") {
		t.Errorf("exit code = %d, stderr = %q; want %d and the --config message", code, stderr.String(), ExitFailed)
	}
}

// SEC-8: outside developer mode the agent requires TLS credentials.
func TestServeRefusesMissingTLSCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(`{"listen": "127.0.0.1:0", "state_dir": "state"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"serve", "--config", path}, &stdout, &stderr); code != ExitFailed {
		t.Errorf("exit code = %d, want %d", code, ExitFailed)
	}
	if !strings.Contains(stderr.String(), "mutual TLS is not configured") {
		t.Errorf("stderr %q does not explain the refusal", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "state")); !os.IsNotExist(err) {
		t.Errorf("the state location was created before the refusal (stat error: %v)", err)
	}
}

// The agent starts its runners with the command line that runner.Command
// builds. This parser must understand exactly that, or no process starts.
func TestRunnerCommandLineIsUnderstood(t *testing.T) {
	dir := t.TempDir()
	args := runner.Command("remote-agent", process.Dir(dir), nativeContainment()).Args[1:]
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, &stdout, &stderr)
	// The directory holds no request, so the runner fails, which shows that
	// the command line reached it with the directory.
	if code != ExitFailed || !strings.Contains(stderr.String(), "reading the request") {
		t.Errorf("exit code = %d, stderr = %q; want %d from the runner, which found no request", code, stderr.String(), ExitFailed)
	}
}

func nativeContainment() string {
	if runtime.GOOS == "windows" {
		return "job_object"
	}
	return "process_group"
}

func TestRunnerNeedsItsDirectory(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"runner", "--containment", nativeContainment()}, &stdout, &stderr); code != ExitUsage {
		t.Errorf("exit code = %d (%s), want %d", code, stderr.String(), ExitUsage)
	}
}

func TestRunnerRequiresSupportedContainment(t *testing.T) {
	for _, option := range []string{"", "unknown", "process_group", "job_object", "cgroup"} {
		args := []string{"runner", "--process-dir", t.TempDir()}
		if option != "" {
			args = append(args, "--containment", option)
		}
		var stdout, stderr bytes.Buffer
		code := Run(t.Context(), args, &stdout, &stderr)
		valid := option == nativeContainment() || option == "cgroup" && runtime.GOOS == "linux"
		if valid {
			if code != ExitFailed || !strings.Contains(stderr.String(), "reading the request") {
				t.Errorf("%q failed to reach runner: %d %s", option, code, stderr.String())
			}
		} else if code != ExitUsage || !strings.Contains(stderr.String(), "containment") {
			t.Errorf("%q: want usage error about containment, got %d %s", option, code, stderr.String())
		}
	}
}
