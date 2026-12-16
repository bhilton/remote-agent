//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

// TestGuestOptIn checks both entry points before either can reach Lima.
func TestGuestOptIn(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	names := []string{"force-restart-instance", "reboot-bundle", "reboot-evidence", "rehearsal-instance", "rehearsal-bundle", "rehearsal-evidence"}
	for mask := range 64 {
		f := flag.NewFlagSet("guest", flag.ContinueOnError)
		for i, name := range names {
			f.String(name, "", "")
			if mask&(1<<i) != 0 {
				if err := f.Set(name, "fixture"); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, restart := range []bool{true, false} {
			enabled, err := guestOptIn(f, restart)
			want := restart && mask == 7 || !restart && mask == 56
			invalid := mask != 0 && mask != 7 && mask != 56
			if enabled != want || (err != nil) != invalid {
				t.Errorf("flags %06b restart %t enabled %t err %v", mask, restart, enabled, err)
			}
		}
	}
}

// TestUbuntuController observes the real controller through two local
// authenticated sockets. Only the guest and management commands are scripted.
func TestUbuntuController(t *testing.T) {
	covers(t, "QA-1", "REL-2", "PLAT-1", "SEC-8", "ADR 0047")
	if runtime.GOOS == "windows" {
		t.Skip("Lima uses Unix sockets in /tmp")
	}
	for scenario, want := range map[string]string{
		"initial 500": "inconclusive", "lost POST": "inconclusive",
		"pending": "passed", "lost launch": "passed", "missing": "inconclusive", "no return": "inconclusive", "old kernel": "inconclusive", "continuity": "inconclusive",
		"schema and cleanup": "failed", "pin": "infrastructure_error", "marker": "infrastructure_error", "stop": "infrastructure_error", "rejected": "infrastructure_error", "probe": "infrastructure_error", "lifetime": "infrastructure_error",
	} {
		t.Run(scenario, func(t *testing.T) {
			s := provision(t)
			r := newRehearsal(t, s, "fixture")
			r.lifetime = time.Minute
			r.file = testJournal(t).file
			r.request = time.Second
			r.recovery = 4 * time.Second
			if scenario == "lifetime" {
				r.recovery = 24 * time.Hour
			}
			if scenario == "old kernel" || scenario == "no return" {
				r.recovery = 50 * time.Millisecond
			}
			dir, err := os.MkdirTemp("/tmp", "restart-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			original := filepath.Join(dir, "api")
			r.socket = original
			var posts, lookups atomic.Int32
			opened, closed := 0, 0
			r.forward = func(ctx context.Context, address string) (func() error, error) {
				recovered := opened == 1
				if recovered != (r.socket != original) || opened != closed || address != "127.0.0.1:12345" {
					t.Fatal("incorrect forward", r.socket, address)
				}
				opened++
				srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch q.Method + " " + q.URL.RequestURI() {
					case "GET /v1/agent":
						if scenario == "initial 500" {
							w.WriteHeader(500)
							fmt.Fprint(w, `{"error":{"code":"internal","message":"unexplained"}}`)
							return
						}
						boot := "before"
						if recovered {
							boot = "after"
							if scenario == "pin" {
								t.Error("HTTP reached unpinned agent")
							}
						}
						fmt.Fprintf(w, `{"version":"test","os":"linux","arch":"arm64","started_at":"2026-01-01T00:00:00Z","developer_mode":false,"boot_id":%q,"boot_mode":"normal"}`, boot)
					case "POST /v1/processes":
						if recovered {
							t.Error("resubmission")
						}
						posts.Add(1)
						if scenario == "lost POST" {
							panic(http.ErrAbortHandler)
						}
						w.WriteHeader(201)
						fmt.Fprint(w, strings.Replace(rebootRunning, "request-1", r.workload.RequestID, 1))
					case "GET /v1/processes/process-1":
						if !recovered {
							t.Error("early lookup")
						}
						lookups.Add(1)
						switch scenario {
						case "missing":
							w.WriteHeader(404)
							fmt.Fprint(w, `{"error":{"code":"process_not_found","message":"missing"}}`)
						case "schema and cleanup":
							fmt.Fprint(w, `{}`)
						default:
							fmt.Fprint(w, strings.Replace(rebootProcessPrefix, "request-1", r.workload.RequestID, 1)+`"state":"finished","finished_at":"2026-01-01T00:00:03Z","outcome":"interrupted","detail":"lost","interrupt_reason":"reboot"}`)
						}
					default:
						t.Error("unexpected request", q.URL)
					}
				}))
				srv.Listener.Close()
				srv.Listener, err = net.Listen("unix", r.socket)
				if err != nil {
					t.Fatal(err)
				}
				leaf := s.agent
				if scenario == "pin" && recovered {
					leaf = issue(t, s.agentCA, "other", x509.ExtKeyUsageServerAuth, 0)
				}
				srv.TLS = s.serverConfig(t, leaf)
				srv.StartTLS()
				return func() error { closed++; srv.Close(); return nil }, nil
			}
			initialUnit := r.unit
			var synced, probed, confirmed, moved bool
			var stopped, released, scrubbed, removed bool
			launches, actions, observations := 0, 0, 0
			if scenario == "pending" {
				// Only this stand-in can be resolved on PATH. It cannot exit until
				// the host has independently tried SSH.
				t.Setenv("PATH", dir)
				t.Setenv("OBSERVED", filepath.Join(dir, "observed"))
				script := `#!/bin/sh
test "$*" = "restart --force fixture" || exit 1
while test ! -f "$OBSERVED"; do /bin/sleep 0.01; done
echo observed
`
				if err := os.WriteFile(filepath.Join(dir, "limactl"), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			r.requestReboot = func(ctx context.Context) (bool, error) {
				actions++
				deadline, _ := ctx.Deadline()
				if !probed || posts.Load() != 1 || closed != 1 || (scenario == "pending" && time.Until(deadline) <= r.request) {
					t.Fatal("unprepared restart")
				}
				if scenario == "pending" {
					return r.forceRestart(ctx)
				}
				return scenario == "rejected", io.EOF
			}
			const old = "11111111-1111-4111-8111-111111111111"
			const fresh = "22222222-2222-4222-8222-222222222222"
			const listen = "\n" + `{"address":"127.0.0.1:12345","pid":41,"started_at":"2026-01-01T00:00:00Z"}`
			r.ssh = func(ctx context.Context, script string, _ io.Reader) (string, error) {
				if actions > 0 && scenario != "rejected" && !confirmed {
					if !strings.Contains(script, "/marker /proc/sys/kernel/random/boot_id") {
						t.Fatal("unconfirmed guest mutation", script)
					}
					observations++
					switch scenario {
					case "pending":
						if err := os.WriteFile(filepath.Join(dir, "observed"), nil, 0600); err != nil {
							t.Fatal(err)
						}
					case "old kernel":
						return r.marker + "\n" + old, nil
					case "no return":
						return "", limavm.ErrTransient
					case "marker":
						return "other\n" + fresh, nil
					}
					confirmed = true
					return r.marker + "\n" + fresh, nil
				}
				switch {
				case strings.Contains(script, "mkdir "):
					return old, nil
				case strings.Contains(script, "tar -xf"):
				case strings.Contains(script, "sync "):
					if r.marker == "" || !strings.Contains(script, r.marker) || !strings.HasSuffix(script, "sync remote-agent testprog agent.json agent.crt agent.key client-ca.crt marker . ..") || launches != 0 {
						t.Fatal("unsafe sync", script)
					}
					synced = true
				case strings.Contains(script, "mv state/agent/listen.json"):
					if !confirmed || moved || strings.Count(script, "sha256sum -c --status -") != 1 {
						t.Fatal("invalid recovery preparation", script)
					}
					for _, name := range []string{"remote-agent", "testprog", "agent.json", "agent.crt", "agent.key", "client-ca.crt"} {
						if !strings.Contains(script, "  "+name+"\n") {
							t.Errorf("missing recovery checksum for %s", name)
						}
					}
					moved = true
				case strings.Contains(script, "systemd-run"):
					launches++
					if !synced {
						t.Fatal("launch before sync")
					}
					if launches == 1 {
						return strings.Repeat("a", 32) + listen, nil
					}
					if !moved || launches != 2 || strings.Contains(script, initialUnit) {
						t.Fatal("invalid recovery launch")
					}
					if scenario == "lost launch" {
						return "", limavm.ErrTransient
					}
				case strings.Contains(script, "cat \"$d/state/agent/listen.json\""):
					if launches != 2 {
						t.Fatal("stale listener")
					}
					return strings.Repeat("b", 32) + listen, nil
				case strings.Contains(script, "/dev/tcp/"):
					if scenario == "probe" {
						return "", io.EOF
					}
					probed = true
				case strings.Contains(script, "touch release"):
					released = true
				case strings.Contains(script, "systemctl stop"):
					if confirmed && !strings.Contains(script, "check InvocationID="+strings.Repeat("b", 32)) {
						t.Fatal("unverified stop")
					}
					stopped = true
					if scenario == "stop" || scenario == "schema and cleanup" {
						return "", limavm.ErrTrust
					}
				case strings.Contains(script, "rm -f agent.key"):
					scrubbed = true
				case strings.Contains(script, "rm -rf"):
					removed = true
				case strings.Contains(script, "ActiveState"):
					if scenario == "continuity" && lookups.Load() > 0 {
						return "", errors.New("unit changed")
					}
				default:
					t.Fatal(script)
				}
				return "", nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			err = r.finishGuest(r.exercise(ctx, ctx, ctx, &delivery{revision: "test"}))
			if r.result.classification != want || (err == nil) != (want == "passed") {
				t.Fatalf("result %+v err %v", r.result, err)
			}
			wantPost := scenario != "initial 500"
			wantAction := wantPost && scenario != "lost POST" && scenario != "probe" && scenario != "lifetime"
			wantObservation := wantAction && scenario != "rejected"
			if actions > 1 || (actions == 1) != wantAction || posts.Load() > 1 || (posts.Load() == 1) != wantPost || observations > 1 || (observations == 1) != wantObservation {
				t.Errorf("actions %d observations %d posts %d", actions, observations, posts.Load())
			}
			wantTunnels := 1
			if confirmed {
				wantTunnels++
			}
			if opened != closed || opened != wantTunnels {
				t.Errorf("tunnels opened %d closed %d want %d", opened, closed, wantTunnels)
			}
			wantRelease := wantPost && !wantObservation
			wantStop := !wantObservation || confirmed
			wantScrub := wantStop && scenario != "stop" && scenario != "schema and cleanup"
			if released != wantRelease || stopped != wantStop || scrubbed != wantScrub || removed != (want == "passed") {
				t.Errorf("release %t stop %t scrub %t removed %t", released, stopped, scrubbed, removed)
			}
			if scenario == "pending" {
				data, err := os.ReadFile(r.file.Name())
				if err != nil || !strings.Contains(string(data), `"stdout":"observed\n"`) || !strings.Contains(string(data), `"simulated":true`) {
					t.Errorf("completion evidence %s, %v", data, err)
				}
			}
		})
	}
}

// TestRestartIntent prevents action if the final prerequisite cannot be written.
func TestRestartIntent(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	r := &rehearsal{rebootRun: testJournal(t)}
	r.file.Close()
	r.requestReboot = func(context.Context) (bool, error) { t.Fatal("disrupted without intent"); return false, nil }
	r.recovery = time.Minute
	if err := r.restart(t.Context(), time.Now().Add(time.Hour), nil, nil, "id"); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}
