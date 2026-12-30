//go:build !acceptance_bundle

package acceptance

import (
	"crypto/x509"
	"os"
	"strings"
	"testing"
)

// TestUntrustedTiming compares each client observation with the server's refusal.
func TestUntrustedTiming(t *testing.T) {
	covers(t, "SEC-1", "SEC-7")
	if os.Getenv("PYTHON_CLIENT_INTEGRATION") != "1" {
		t.Skip("requires the installed wheel")
	}
	python, _ := installPythonClient(t)
	s := provision(t)
	a := startWithCredentials(t, s.config(t), append(s.settings(), portableContainment)...)
	other := issue(t, s.agentCA, "other", x509.ExtKeyUsageClientAuth, 0)
	putPEM(t, s.dir, "client.crt", other.PEM)
	putPEM(t, s.dir, "client.key", other.KeyPEM)

	for _, mode := range []string{"tls12", "immediate", "delayed", "read-first"} {
		t.Run(mode, func(t *testing.T) {
			before := len(startupLogLines(t, a))
			out := runPythonCommand(t, ".", python, "-I", "untrusted_probe.py", a.Listen.Address, s.dir, mode)
			t.Logf("client %s", out)
			causes := map[string]int{}
			refused := 0
			for _, entry := range startupLogLines(t, a)[before:] {
				msg, _ := entry["msg"].(string)
				peer, ok := strings.CutPrefix(msg, "http: TLS handshake error from ")
				if !ok {
					continue
				}
				_, reason, _ := strings.Cut(peer, ": ")
				causes[reason]++
				if strings.Contains(reason, "certificate signed by unknown authority") || reason == "tls: client didn't provide a certificate" {
					refused++
				} else {
					t.Errorf("unexpected handshake failure: %s", reason)
				}
			}
			t.Logf("server %v", causes)
			if refused != 100 {
				t.Errorf("saw %d certificate refusals, want 100", refused)
			}
		})
	}
}
