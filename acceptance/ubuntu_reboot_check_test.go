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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

// TestServiceBootOptIn keeps automatic boot testing separate from every
// case that starts its own recovery agent.
func TestServiceBootOptIn(t *testing.T) {
	covers(t, "QA-1", "REL-3", "ADR 0048")
	action := flag.Lookup("service-boot-instance")
	if action == nil || action.DefValue != "" {
		t.Fatal("missing dedicated service boot opt-in with no default instance")
	}
}

// TestGracefulOptIn requires a dedicated target so the graceful case can
// never be selected by a forced restart or rehearsal invocation.
func TestGracefulOptIn(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	action := flag.Lookup("graceful-reboot-instance")
	if action == nil || action.DefValue != "" {
		t.Fatal("missing explicit graceful reboot opt-in without a default target")
	}
}

// TestNonReturnOptIn requires an explicit target for the one-way stop.
func TestNonReturnOptIn(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	action := flag.Lookup("force-stop-instance")
	if action == nil || action.DefValue != "" {
		t.Fatal("missing dedicated force-stop opt-in with no default instance")
	}
}

// TestGuestOptIn checks all entry points before any can reach Lima.
func TestGuestOptIn(t *testing.T) {
	covers(t, "QA-1", "ADR 0022", "ADR 0047")
	names := []string{"force-restart-instance", "reboot-bundle", "reboot-evidence", "rehearsal-instance", "rehearsal-bundle", "rehearsal-evidence", "graceful-reboot-instance", "force-stop-instance", "service-boot-instance", "rescue-instance", "rescue-normal", "rescue-cache"}
	valid := map[int]string{7: names[0], 56: names[3], 70: names[6], 134: names[7], 262: names[8], 3590: names[9]}
	for mask := range 1 << len(names) {
		f := flag.NewFlagSet("guest", flag.ContinueOnError)
		for i, name := range names {
			f.String(name, "", "")
			if mask&(1<<i) != 0 {
				if err := f.Set(name, "fixture"); err != nil {
					t.Fatal(err)
				}
			}
		}
		for expected, restart := range valid {
			enabled, err := guestOptIn(f, restart)
			want := mask == expected
			invalid := mask != 0 && valid[mask] == ""
			if enabled != want || (err != nil) != invalid {
				t.Errorf("flags %012b action %s enabled %t err %v", mask, restart, enabled, err)
			}
		}
	}
}

// TestUbuntuController observes the real controller through two local
// authenticated sockets. Only the guest and management commands are scripted.
func TestUbuntuController(t *testing.T) {
	covers(t, "QA-1", "REL-2", "PLAT-1", "SEC-8", "ADR 0047", "ADR 0051")
	if runtime.GOOS == "windows" {
		t.Skip("Lima uses Unix sockets in /tmp")
	}
	scenarios := map[string]string{
		"graceful no outcome":  "failed",
		"graceful interrupted": "passed", "graceful nonzero": "passed", "graceful lost": "passed", "graceful rejected": "infrastructure_error",
		"graceful no journal": "infrastructure_error", "graceful inactive": "infrastructure_error", "graceful clock": "infrastructure_error",
		"graceful trust": "infrastructure_error", "graceful no code": "failed", "graceful missing": "inconclusive",
		"graceful stale": "inconclusive", "graceful wrong boot": "inconclusive", "graceful malformed": "inconclusive", "graceful wrong PID": "inconclusive", "graceful failed job": "inconclusive",
		"initial unavailable": "infrastructure_error", "recovery unavailable": "passed",
		"initial 500": "inconclusive", "lost POST": "inconclusive",
		"non-return": "passed", "pending": "passed", "lost launch": "passed", "missing": "inconclusive", "no return": "inconclusive", "old kernel": "inconclusive", "continuity": "inconclusive",
		"schema and cleanup": "failed", "pin": "infrastructure_error", "marker": "infrastructure_error", "stop": "infrastructure_error", "rejected": "infrastructure_error", "probe": "infrastructure_error", "lifetime": "infrastructure_error",
	}
	exits := map[string]struct {
		code    int
		verdict string
		extra   string
	}{
		"graceful exited":               {143, "passed", `,"detail":"terminated"`},
		"graceful missing exited":       {143, "inconclusive", `,"detail":"terminated"`},
		"graceful missing invalid":      {6, "failed", ""},
		"graceful no detail":            {143, "passed", ""},
		"graceful killed":               {137, "passed", ""},
		"graceful success":              {0, "failed", ""},
		"graceful gate released":        {6, "failed", ""},
		"graceful other exit":           {5, "failed", ""},
		"graceful contradictory reason": {143, "failed", `,"interrupt_reason":"reboot"`},
		"graceful continuity":           {143, "inconclusive", ""},
		"graceful unchanged boot":       {143, "failed", ""},
		"forced exit":                   {143, "failed", ""},
	}
	for name, exit := range exits {
		scenarios[name] = exit.verdict
	}
	for scenario, want := range scenarios {
		exit, recorded := exits[scenario]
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
							if scenario != "graceful unchanged boot" {
								boot = "after"
							}
							if scenario == "pin" {
								t.Error("HTTP reached unpinned agent")
							}
						}
						ready := scenario != "initial unavailable" && !(recovered && scenario == "recovery unavailable")
						fmt.Fprintf(w, `{"version":"0.0.0-dev","os":"linux","arch":"arm64","instance_id":"instance-%t","started_at":"2026-01-01T00:00:00Z","developer_mode":false,"request_index_complete":%t,"process_containment":"cgroup","process_containment_available":%t,"process_cleanup_ready":%t,"boot_id":%q,"boot_mode":"normal"}`, recovered, ready, ready, ready, boot)
					case "POST /v1/processes":
						checkSubmittedInstance(t, q, "instance-false")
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
						finished := strings.Replace(rebootProcessPrefix, "request-1", r.workload.RequestID, 1) + `"state":"finished","finished_at":"2026-01-01T00:00:03Z"`
						if recorded {
							fmt.Fprintf(w, `%s,"outcome":"exited","exit_code":%d%s}`, finished, exit.code, exit.extra)
							return
						}
						switch scenario {
						case "graceful no outcome":
							fmt.Fprint(w, finished+"}")
						case "graceful no code":
							fmt.Fprint(w, finished+`,"outcome":"exited"}`)
						case "missing":
							w.WriteHeader(404)
							fmt.Fprint(w, `{"error":{"code":"process_not_found","message":"missing"}}`)
						case "schema and cleanup":
							fmt.Fprint(w, `{}`)
						default:
							fmt.Fprint(w, finished+`,"outcome":"interrupted","detail":"lost","interrupt_reason":"reboot"}`)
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
			if scenario == "pending" || scenario == "non-return" {
				// Only this stand-in can be resolved on PATH. It cannot exit until
				// the host has independently observed the guest.
				t.Setenv("PATH", dir)
				t.Setenv("EXPECTED", "restart")
				if scenario == "non-return" {
					r.nonReturn = true
					r.recovery = 2 * time.Second
					t.Setenv("EXPECTED", "stop")
					r.status = func(ctx context.Context) (string, error) {
						observations++
						if err := os.WriteFile(filepath.Join(dir, "observed"), nil, 0600); err != nil {
							t.Fatal(err)
						}
						return "Stopped", nil
					}
				}
				t.Setenv("OBSERVED", filepath.Join(dir, "observed"))
				script := `#!/bin/sh
test "$*" = "$EXPECTED --force fixture" || exit 1
while test ! -f "$OBSERVED"; do /bin/sleep 0.01; done
echo observed
if test "$EXPECTED" = stop; then exit 1; fi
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
				if scenario == "pending" || scenario == "non-return" {
					if r.nonReturn {
						data, e := os.ReadFile(r.file.Name())
						if e != nil || !strings.Contains(string(data), `"action":"stop --force"`) {
							t.Fatal("missing stop intent")
						}
					}
					return r.forceAction(ctx)
				}
				return scenario == "rejected", io.EOF
			}
			if strings.HasPrefix(scenario, "graceful ") {
				r.enableGraceful()
			}
			var persistent, queried bool
			const old = "11111111-1111-4111-8111-111111111111"
			const fresh = "22222222-2222-4222-8222-222222222222"
			const listen = "\n" + `{"address":"127.0.0.1:12345","pid":41,"started_at":"2026-01-01T00:00:00Z"}`
			r.ssh = func(ctx context.Context, script string, _ io.Reader) (string, error) {
				if r.nonReturn && actions > 0 {
					t.Fatal("guest operation after stop", script)
				}
				if strings.Contains(script, "systemctl reboot") {
					actions++
					data, e := os.ReadFile(r.file.Name())
					if !r.graceful || !persistent || !probed || posts.Load() != 1 || closed != 1 || strings.Count(script, "sudo -n systemctl reboot") != 1 || e != nil || !strings.Contains(string(data), `"monotonic_us":100`) || !strings.Contains(string(data), `"action":"sudo -n systemctl reboot"`) {
						t.Fatal("unsafe reboot", script)
					}
					if !strings.Contains(string(data), "interrupted or exited with code 143 or 137") {
						t.Error("missing graceful outcome expectations")
					}
					switch scenario {
					case "graceful lost":
						return "", limavm.ErrTransient
					case "graceful trust":
						return "", limavm.ErrTrust
					case "graceful rejected", "graceful nonzero":
						// Run the controller shell with only a stand-in for sudo. A failed
						// dispatch can mean systemd queued the reboot but lost its reply.
						marker := filepath.Join(dir, "dispatched")
						stub := `sudo() {
 if test "$2" = "-l"; then test "${ALLOW:-no}" = yes; return; fi
 echo "$*" >> "$MARKER"
 return 1
}
`
						cmd := exec.CommandContext(ctx, "/bin/sh", "-c", stub+script)
						cmd.Env = []string{"PATH=" + dir, "MARKER=" + marker}
						if scenario == "graceful nonzero" {
							cmd.Env = append(cmd.Env, "ALLOW=yes")
						}
						out, err := cmd.Output()
						calls, readErr := os.ReadFile(marker)
						if scenario == "graceful rejected" && !errors.Is(readErr, os.ErrNotExist) || scenario == "graceful nonzero" && string(calls) != "-n systemctl reboot\n" {
							t.Fatalf("unexpected dispatch %q", calls)
						}
						return strings.TrimSpace(string(out)), err
					}
					return "acknowledged", nil
				}
				if actions > 0 && scenario != "rejected" && scenario != "graceful rejected" && !confirmed {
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
				case strings.Contains(script, "journalctl"):
					boot := strings.ReplaceAll(old, "-", "")
					if !r.graceful || !strings.Contains(script, "sudo -n journalctl") || !strings.Contains(script, "/var/log/journal/$(cat /etc/machine-id)") || !strings.Contains(script, "_BOOT_ID="+boot) {
						t.Fatal("wrong journal", script)
					}
					if !confirmed {
						if probed {
							t.Fatal("late preflight")
						}
						persistent = true
						if scenario == "graceful no journal" {
							return "", nil
						}
						return `{"_BOOT_ID":"` + boot + `"}`, nil
					}
					if lookups.Load() != 1 || stopped {
						t.Fatal("journal out of order")
					}
					if strings.Contains(script, initialUnit) {
						if scenario == "graceful interrupted" {
							if !strings.Contains(script, "--reverse") || !strings.Contains(script, "-n 8") {
								t.Fatal("expected bounded newest-first diagnostics", script)
							}
							return strings.Repeat("x", 600) + "\nshutdown event", nil
						}
						return "", io.EOF
					}
					queried = true
					entry := `{"_BOOT_ID":"` + boot + `","__MONOTONIC_TIMESTAMP":"101","_PID":"1","UNIT":"multi-user.target","JOB_TYPE":"stop","JOB_RESULT":"done"}`
					switch scenario {
					case "graceful missing", "graceful missing exited", "graceful missing invalid":
						return "", io.EOF
					case "graceful stale":
						entry = strings.Replace(entry, "101", "100", 1)
					case "graceful wrong boot":
						entry = strings.Replace(entry, boot, strings.ReplaceAll(fresh, "-", ""), 1)
					case "graceful malformed":
						entry = strings.Replace(entry, "101", "bad", 1)
					case "graceful wrong PID":
						entry = strings.Replace(entry, `"1"`, `"2"`, 1)
					case "graceful failed job":
						entry = strings.Replace(entry, "done", "failed", 1)
					}
					return entry, nil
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
					if r.graceful {
						active := strings.Index(script, "systemctl is-active --quiet multi-user.target")
						if active <= strings.Index(script, "check InvocationID") || strings.Index(script, "CLOCK_MONOTONIC") <= active {
							t.Fatal("probe order", script)
						}
						if scenario == "graceful inactive" {
							return "", io.EOF
						}
						if scenario == "graceful clock" {
							return "invalid", nil
						}
						return "100", nil
					}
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
					if (scenario == "continuity" || scenario == "graceful continuity") && lookups.Load() > 0 {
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
			if r.nonReturn {
				if actions != 1 || observations < 2 || opened != 1 || closed != 1 || launches != 1 || posts.Load() != 1 || lookups.Load() != 0 || r.confirmed {
					t.Fatal("unexpected stop sequence", actions, observations, opened, closed, launches, posts.Load(), lookups.Load())
				}
				checkNonReturnJournal(t, r, observations)
				return
			}
			if scenario == "recovery unavailable" && (lookups.Load() != 1 || r.result.identity != "changed" || r.result.process != "passed") {
				t.Fatalf("lost recovery evidence: %+v, lookups %d", r.result, lookups.Load())
			}
			wantPost := scenario != "initial 500" && scenario != "initial unavailable"
			wantAction := wantPost && scenario != "lost POST" && scenario != "probe" && scenario != "lifetime" && scenario != "graceful no journal" && scenario != "graceful inactive" && scenario != "graceful clock"
			wantObservation := wantAction && scenario != "rejected" && scenario != "graceful rejected" && scenario != "graceful trust"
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
			wantRelease := wantPost && !wantObservation && scenario != "graceful trust"
			wantStop := !wantObservation && scenario != "graceful trust" || confirmed
			wantScrub := wantStop && scenario != "stop" && scenario != "schema and cleanup"
			if released != wantRelease || stopped != wantStop || scrubbed != wantScrub || removed != (want == "passed") {
				t.Errorf("release %t stop %t scrub %t removed %t", released, stopped, scrubbed, removed)
			}
			if r.graceful {
				data, e := os.ReadFile(r.file.Name())
				// Missing shutdown evidence cannot erase an observed violation.
				complete := want == "passed" || (recorded && want == "failed" && scenario != "graceful missing invalid")
				if recorded && (r.result.reason != "not_applicable" || !strings.Contains(string(data), fmt.Sprintf(`"exit_code":%d`, exit.code)) || !strings.Contains(string(data), `"reason":"not_applicable"`)) {
					t.Errorf("missing exit findings %s", data)
				}
				if scenario == "graceful unchanged boot" && (r.result.identity != "failed" || r.result.process != "passed") {
					t.Errorf("expected only boot identity to fail: %+v", r.result)
				}
				if queried != confirmed || (r.measurement == "complete") != complete || e != nil || !strings.Contains(string(data), `"measurement":"`+r.measurement+`"`) || !strings.Contains(string(data), `"classification":"`+want+`"`) {
					t.Errorf("wrong measurement %s %v", data, e)
				}
				if strings.HasSuffix(scenario, "exited") && (r.result.process != "passed" || !strings.Contains(string(data), `"detail":"terminated"`)) {
					t.Errorf("missing recorded exit %s", data)
				}
				if scenario == "graceful missing" && r.result.process != "passed" {
					t.Fatal("lost process verdict")
				}
				if scenario == "graceful interrupted" && !strings.Contains(string(data), "shutdown event") {
					t.Fatal("shutdown diagnostics truncated")
				}
				if (scenario == "graceful lost" || scenario == "graceful nonzero") && !strings.Contains(string(data), `"reply":"uncertain"`) {
					t.Fatal("lost reply")
				}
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
