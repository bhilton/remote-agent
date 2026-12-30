//go:build !acceptance_bundle

package acceptance

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

func pythonController(t *testing.T, python string) {
	covers(t, "SEC-1", "SEC-5", "SEC-7", "PROC-1", "PROC-2", "PROC-3", "PROC-9", "PROC-12", "ADR 0045")
	for _, mode := range []string{"files", "submission", "submission-retained", "submission-independent", "live-restart", "inspect", "commands"} {
		t.Run(mode, func(t *testing.T) { controllerCases(t, python, mode) })
	}
}

func controllerCases(t *testing.T, python, mode string) {
	s := provision(t)
	cfg := s.config(t)
	settings := append(s.settings(), portableContainment)
	submission := strings.HasPrefix(mode, "submission")
	if submission {
		settings = append(settings, withSetting("boot_mode", client.BootModeNormal))
	}
	a := startWithCredentials(t, cfg, settings...)
	settings = append(settings, withSetting("listen", a.Listen.Address))
	restart := func() {
		startWithCredentials(t, cfg, settings...)
	}
	controller := func(t *testing.T, options ...string) *exec.Cmd {
		t.Helper()
		// Ignore PYTHONPATH and user packages but keep the CLI's sibling modules.
		args := []string{
			"-E", "-s", "controller.py",
			"--agent", a.BaseURL,
			"--ca", filepath.Join(s.dir, "agent-ca.crt"),
			"--cert", filepath.Join(s.dir, "client.crt"),
			"--key", filepath.Join(s.dir, "client.key"),
		}
		args = append(args, options...)
		cmd := exec.CommandContext(t.Context(), python, args...)
		cmd.Dir = filepath.Join("..", "examples", "controller")
		return cmd
	}
	command := func(t *testing.T, results string, argv []string, options ...string) *exec.Cmd {
		t.Helper()
		args := append([]string{"--results", results, "--expected-instance-id=" + a.InstanceID}, options...)
		args = append(args, "--")
		return controller(t, append(args, argv...)...)
	}
	if mode == "files" {
		controllerFiles(t, a, controller, restart)
		return
	}
	if submission {
		before := inspectTransition(t, a, s.agent, client.BootModeNormal)
		boot := client.BootModeNormal
		if mode != "submission" {
			boot = client.BootModeRecovery
			settings = append(settings, withSetting("boot_mode", boot))
		}
		independent := mode == "submission-independent"
		if independent {
			settings = append(settings, withSetting("state_dir", "other"))
		}
		controllerSubmission(t, a, command, independent, func() *Agent {
			b := startWithCredentials(t, cfg, settings...)
			after := inspectTransition(t, b, s.agent, boot)
			if b.BaseURL != a.BaseURL || (b.StateDir != a.StateDir) != independent ||
				before.InstanceID == after.InstanceID || before.BootID != after.BootID {
				t.Fatalf("unexpected transition from %s %s %+v to %s %s %+v", a.BaseURL, a.StateDir, before, b.BaseURL, b.StateDir, after)
			}
			return b
		})
		return
	}
	if mode == "live-restart" {
		controllerLive(t, command, a.Kill, restart)
		return
	}
	if mode == "inspect" {
		covers(t, "OPS-8", "ADR 0053")
		inspect := func(a *Agent) {
			t.Helper()
			want, err := a.Client.Agent(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			out, err := controller(t, "--inspect").Output()
			if exit, ok := err.(*exec.ExitError); ok {
				t.Fatalf("inspect: %v: %s", exit, exit.Stderr)
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				InstanceID string `json:"instance_id"`
				BootMode   string `json:"boot_mode"`
			}
			if err := json.Unmarshal(out, &got); err != nil || got.InstanceID == "" || got.InstanceID != want.InstanceID || got.BootMode != want.BootMode {
				t.Fatalf("unexpected inspection %s (%v)", out, err)
			}
		}
		inspect(a)
		a.Kill()
		out, err := controller(t, "--inspect", "--connect-timeout", "2").Output()
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exit.ExitCode() != 2 || len(out) != 0 || !bytes.Contains(exit.Stderr, []byte("inspect:")) {
			t.Fatalf("unexpected inspection during outage: stdout %q, error %+v", out, err)
		}
		b := startWithCredentials(t, cfg, settings...)
		if b.BaseURL != a.BaseURL || b.InstanceID == a.InstanceID {
			t.Fatalf("unexpected restart from %s %s to %s %s", a.BaseURL, a.InstanceID, b.BaseURL, b.InstanceID)
		}
		inspect(b)
		return
	}
	t.Run("live", func(t *testing.T) { controllerLive(t, command, nil, nil) })
	run := func(t *testing.T, results string, argv []string, status int) ([]byte, string) {
		t.Helper()
		cmd := command(t, results, argv, "--submission-recovery-timeout", "3")
		if status == 2 {
			switch os.Getenv("AUTH_CONTROL") {
			case "missing":
				cmd.Args[3] = "missing-controller.py"
			case "delayed", "http":
				cmd.Args[3] = "observe.py"
			}
		}
		var diagnostics bytes.Buffer
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != status {
			t.Fatalf("controller: %v, want exit %d, stdout %s, stderr %s", err, status, out, &diagnostics)
		}
		return out, diagnostics.String()
	}
	binary := make([]byte, 257*256)
	argv := steps("err:separate")
	for i := range binary {
		binary[i] = byte(i)
	}
	for range 257 {
		argv = append(argv, "bytes:")
	}
	for _, tc := range []struct {
		name           string
		args           []string
		status         int
		outcome        string
		code           int
		stdout, stderr []byte
	}{
		{"binary", argv, 0, "exited", 0, binary, []byte("separate")},
		{"nonzero", steps("out:before", "err:problem", "exit:7"), 1, "exited", 7, []byte("before"), []byte("problem")},
		{"missing", []string{filepath.Join(t.TempDir(), "missing")}, 1, "start_failed", 0, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "results")
			out, _ := run(t, dir, tc.args, tc.status)
			var summary struct {
				ID        string
				RequestID string `json:"request_id"`
				Outcome   string
				ExitCode  *int `json:"exit_code"`
				Detail    string
				Stdout    bool `json:"stdout_complete"`
				Stderr    bool `json:"stderr_complete"`
			}
			if err := json.Unmarshal(out, &summary); err != nil {
				t.Fatal(err)
			}
			if summary.ID == "" || summary.RequestID == "" || summary.Outcome != tc.outcome || !summary.Stdout || !summary.Stderr {
				t.Fatalf("unexpected result %s", out)
			}
			if tc.outcome == "exited" {
				if summary.ExitCode == nil || *summary.ExitCode != tc.code {
					t.Fatalf("want code %d, got %s", tc.code, out)
				}
			} else if summary.Detail == "" || summary.ExitCode != nil {
				t.Fatalf("missing failure details or spurious exit code: %s", out)
			}
			for name, want := range map[string][]byte{"stdout": tc.stdout, "stderr": tc.stderr} {
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || !bytes.Equal(got, want) {
					t.Errorf("%s: received %d bytes, want %d matching bytes: %v", name, len(got), len(want), err)
				}
			}
		})
	}
	failed := func(t *testing.T, dir string) ([]byte, string) {
		t.Helper()
		mark := filepath.Join(t.TempDir(), "ran")
		out, msg := run(t, dir, steps("mark:"+mark), 2)
		if _, err := os.Stat(mark); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expected no command marker: %v", err)
		}
		return out, msg
	}
	// Python also exits with status 2 when it cannot open the script.
	refused := func(t *testing.T, dir, reason string) {
		t.Helper()
		_, msg := failed(t, dir)
		if !strings.Contains(strings.ToLower(msg), reason) {
			t.Errorf("want %q in diagnostic, got %q", reason, msg)
		}
	}
	t.Run("existing", func(t *testing.T) { refused(t, t.TempDir(), "exist") })
	for _, tc := range []struct {
		name   string
		ca     []byte
		reason string
	}{
		{"untrusted-agent", s.clientCA.PEM, "tls"},
		{"malformed", truncatedBundle(s.agentCA), "ca bundle"},
		{"garbage", bytes.Join([][]byte{s.agentCA.PEM, []byte("junk")}, nil), "ca bundle"},
		{"non-ca", bytes.Join([][]byte{s.agentCA.PEM, s.agent.PEM}, nil), "ca bundle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			putPEM(t, s.dir, "agent-ca.crt", tc.ca)
			t.Cleanup(func() { putPEM(t, s.dir, "agent-ca.crt", s.agentCA.PEM) })
			refused(t, filepath.Join(t.TempDir(), "results"), tc.reason)
		})
	}
	t.Run("issuing-ca", func(t *testing.T) {
		// The supplied issuing CA can itself have an issuer outside the trust bundle.
		issuer := issue(t, s.agentCA, "issuing CA", x509.ExtKeyUsageAny, 0)
		leaf := issue(t, issuer, "agent", x509.ExtKeyUsageServerAuth, 0)
		putPEM(t, s.dir, "agent-ca.crt", issuer.PEM)
		putPEM(t, s.dir, "agent.crt", leaf.PEM)
		putPEM(t, s.dir, "agent.key", leaf.KeyPEM)
		t.Cleanup(func() {
			putPEM(t, s.dir, "agent-ca.crt", s.agentCA.PEM)
			putPEM(t, s.dir, "agent.crt", s.agent.PEM)
			putPEM(t, s.dir, "agent.key", s.agent.KeyPEM)
		})
		run(t, filepath.Join(t.TempDir(), "results"), steps("exit:0"), 0)
	})
	t.Run("untrusted-client", func(t *testing.T) {
		before := list(t, a, client.ProcessFilter{})
		other := issue(t, s.agentCA, "other", x509.ExtKeyUsageClientAuth, 0)
		putPEM(t, s.dir, "client.crt", other.PEM)
		putPEM(t, s.dir, "client.key", other.KeyPEM)
		first := len(startupLogLines(t, a))
		if os.Getenv("AUTH_CONTROL") == "trusted" {
			s.config(t)
		}
		if os.Getenv("AUTH_CONTROL") == "history" {
			s.config(t)
			run(t, filepath.Join(t.TempDir(), "extra"), steps("exit:0"), 0)
			putPEM(t, s.dir, "client.crt", other.PEM)
			putPEM(t, s.dir, "client.key", other.KeyPEM)
		}
		out, msg := failed(t, filepath.Join(t.TempDir(), "results"))
		if os.Getenv("AUTH_CONTROL") == "delayed" {
			rejected := 0
			for _, line := range startupLogLines(t, a)[first:] {
				m, _ := line["msg"].(string)
				if strings.Contains(m, "TLS handshake error") && strings.Contains(m, "certificate signed by unknown authority") {
					rejected++
				}
			}
			lower := strings.ToLower(msg)
			oldMatch := strings.Contains(lower, "tls") || strings.Contains(lower, "connectionreseterror")
			t.Logf("SERVER refusals=%d BODY_ABORTS=%d oldMatch=%t", rejected, strings.Count(msg, "WRITE body 10053"), oldMatch)
			if rejected == 0 {
				t.Error("missing server refusal")
			}
		}
		requireIDs(t, "processes after untrusted submission", list(t, a, client.ProcessFilter{}), before...)
		if len(out) != 0 || !untrustedSubmission(msg, a.InstanceID) {
			t.Errorf("expected uncertain submission after client rejection, got stdout %q, stderr %q", out, msg)
		}
		// Check that the same agent accepts a valid client immediately afterwards.
		if os.Getenv("AUTH_CONTROL") != "followup" {
			s.config(t)
		}
		run(t, filepath.Join(t.TempDir(), "results"), steps("exit:0"), 0)
	})
	t.Run("expired-agent", func(t *testing.T) {
		// A valid certificate is needed for the harness readiness check.
		expired := issue(t, s.agentCA, "expired", x509.ExtKeyUsageServerAuth, -2*time.Hour)
		putPEM(t, s.dir, "agent.crt", expired.PEM)
		putPEM(t, s.dir, "agent.key", expired.KeyPEM)
		refused(t, filepath.Join(t.TempDir(), "results"), "tls")
	})
}

// A TLS 1.3 write can fail before the client reads the rejection alert.
// Check the final diagnosis because earlier retries can fail differently.
func untrustedSubmission(msg, instanceID string) bool {
	msg = strings.TrimSpace(msg)
	final := msg[strings.LastIndexByte(msg, '\n')+1:]
	request, reason, _ := strings.Cut(final, " expected_instance_id="+instanceID+": ")
	requestID, hasRequest := strings.CutPrefix(request, "request_id=")
	return strings.Contains(msg, "Submission outcome unknown") && strings.Contains(msg, "Reconcile") &&
		hasRequest && requestID != "" &&
		(strings.HasPrefix(reason, "TLS failure:") ||
			strings.HasPrefix(reason, "submission recovery timeout: agent connection failed"))
}
