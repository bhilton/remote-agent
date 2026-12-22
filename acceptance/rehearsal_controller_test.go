//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

// TestRehearsalPrerequisites rejects partial opt-ins and incompatible programs.
func TestRehearsalPrerequisites(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "ADR 0047")
	journal := filepath.Join(t.TempDir(), "journal")
	if err := validateRehearsal("fixture", "bundle", journal); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][3]string{{"", "dir", journal}, {"fixture", "", journal}, {"fixture", "dir", ""}, {"--all", "dir", journal}, {"fixture", "dir", "journal"}} {
		if validateRehearsal(args[0], args[1], args[2]) == nil {
			t.Errorf("accepted %v", args)
		}
	}
	bundle := t.TempDir()
	if err := os.Mkdir(filepath.Join(bundle, "api"), 0700); err != nil {
		t.Fatal(err)
	}
	contract, err := os.ReadFile(filepath.Join(contractRoot, "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bundle, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("revision.txt", []byte("abc\n"))
	write("api/openapi.yaml", contract)
	if checkManifest(bundle, "abc") != nil || checkManifest(bundle, "different") == nil {
		t.Fatal("wrong revision decision")
	}
	write("api/openapi.yaml", []byte("wrong"))
	if checkManifest(bundle, "abc") == nil {
		t.Fatal("accepted mismatched contract")
	}
	info := &buildinfo.BuildInfo{Path: agentPackage}
	for k, v := range map[string]string{"GOOS": "linux", "GOARCH": "arm64", "CGO_ENABLED": "0", "vcs": "git", "vcs.modified": "false", "vcs.revision": "abc"} {
		info.Settings = append(info.Settings, debug.BuildSetting{Key: k, Value: v})
	}
	if checkProgram(info, agentPackage, "abc") != nil || checkProgram(info, helperPackage, "abc") == nil {
		t.Fatal("wrong package decision")
	}
	for i, s := range info.Settings {
		info.Settings[i].Value = "wrong"
		if checkProgram(info, agentPackage, "abc") == nil {
			t.Errorf("accepted mismatched %s", s.Key)
		}
		info.Settings[i] = s
	}
}

// TestRehearsalTrust checks that a matching pin cannot bypass chain verification.
func TestRehearsalTrust(t *testing.T) {
	covers(t, "SEC-8", "ADR 0008", "ADR 0047")
	s := provision(t)
	for _, leaf := range []*certificate{issue(t, s.agentCA, "expired", x509.ExtKeyUsageServerAuth, -3*time.Hour), provision(t).agent} {
		cfg := s.config(t)
		pinAgent(cfg, leaf.Cert)
		if err := cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf.Cert}}); !isCertificateError(err) {
			t.Errorf("chain error = %v", err)
		}
	}
	var contacted atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { contacted.Store(true) }))
	defer srv.Close()
	api, err := (rebootCase{url: srv.URL, tls: srv.Client().Transport.(*http.Transport).TLSClientConfig, socket: filepath.Join(t.TempDir(), "absent")}).newClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.Agent(t.Context()); err == nil || contacted.Load() {
		t.Fatal("missing Unix socket permitted TCP")
	}
}

// TestRehearsalController drives the HTTP path through a local Unix socket.
// Management commands are observed only, never executed.
func TestRehearsalController(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "SEC-8", "ADR 0047")
	if runtime.GOOS == "windows" {
		t.Skip("Lima host uses Unix sockets in /tmp")
	}
	for _, scenario := range []string{"restart uncertain", "success", "lost launch", "wrong time", "replacement", "lost POST", "probe failed", "trust lost", "failed journal", "wrong outcome", "stop failed", "tunnel dropped", "tunnel trust lost"} {
		t.Run(scenario, func(t *testing.T) {
			s := provision(t)
			r := newRehearsal(t, s, "fixture")
			r.lifetime = time.Minute
			r.file = testJournal(t).file
			defer r.file.Close()
			private, err := os.MkdirTemp("/tmp", "fixture-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(private)
			r.socket = filepath.Join(private, "api")
			var posts, waits atomic.Int32
			var released, probed atomic.Bool
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch q.Method + " " + q.URL.Path {
				case "GET /v1/agent":
					fmt.Fprint(w, `{"version":"0.0.0-dev","os":"linux","arch":"arm64","started_at":"2026-01-01T00:00:00Z","developer_mode":false,"request_index_complete":true,"process_containment":"cgroup","process_containment_available":true,"process_cleanup_ready":true,"boot_id":"boot-a","boot_mode":"normal"}`)
				case "POST /v1/processes":
					posts.Add(1)
					var req client.StartRequest
					if json.NewDecoder(q.Body).Decode(&req) != nil || req.RequestID != r.workload.RequestID || !slices.Equal(req.Argv, r.workload.Argv) || !strings.Contains(strings.Join(req.Argv, " "), "listen:"+r.dir+"/listen await:"+r.dir+"/release exit:6") {
						t.Errorf("submission %+v", req)
					}
					if scenario == "lost POST" {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(201)
					fmt.Fprint(w, strings.Replace(rebootRunning, "request-1", req.RequestID, 1))
				case "GET /v1/processes/process-1":
					waits.Add(1)
					if !released.Load() || !probed.Load() || q.URL.Query().Get("wait") != "finished" || q.URL.Query().Has("include_output") {
						t.Error("unexpected wait", q.URL)
					}
					code := 6
					if scenario == "wrong outcome" {
						code = 7
					}
					fmt.Fprintf(w, `%s"state":"finished","finished_at":"2026-01-01T00:00:03Z","outcome":"exited","exit_code":%d}`, strings.Replace(rebootProcessPrefix, "request-1", r.workload.RequestID, 1), code)
				default:
					t.Errorf("unexpected HTTP %s %s", q.Method, q.URL)
				}
			}))
			srv.Listener.Close()
			srv.Listener, err = net.Listen("unix", r.socket)
			if err != nil {
				t.Fatal(err)
			}
			leaf := s.agent
			if scenario == "replacement" {
				leaf = issue(t, s.agentCA, "other", x509.ExtKeyUsageServerAuth, 0)
			}
			srv.TLS = s.serverConfig(t, leaf)
			srv.StartTLS()
			defer srv.Close()
			closed, stopped, removed, scrubbed, lost := false, false, false, false, false
			r.forward = func(ctx context.Context, address string) (func() error, error) {
				if address != "127.0.0.1:12345" {
					t.Fatal(address)
				}
				return func() error {
					closed = true
					switch scenario {
					case "tunnel dropped":
						return limavm.ErrTransient
					case "tunnel trust lost":
						lost = true
						return limavm.ErrTrust
					}
					return nil
				}, nil
			}
			r.ssh = func(ctx context.Context, script string, input io.Reader) (string, error) {
				if _, ok := ctx.Deadline(); !ok || lost || strings.Contains(script, "reboot") || !strings.HasPrefix(script, "set -eu\n") {
					t.Fatalf("unsafe management: %s", script)
				}
				switch {
				case strings.Contains(script, "mkdir "):
					return "11111111-1111-4111-8111-111111111111", nil
				case strings.Contains(script, "tar -xf"):
					if input == nil || strings.Count(script, "sha256sum") != 2 {
						t.Fatal("unverified delivery")
					}
				case strings.Contains(script, "systemd-run"):
					if !strings.Contains(script, "--property=Delegate=yes") {
						t.Fatal("ordinary account lacks delegation")
					}
					if scenario == "lost launch" {
						return "", io.EOF
					}
					stamp := "2026-01-01T00:00:00Z"
					if scenario == "wrong time" {
						stamp = "2026-01-01T00:00:01Z"
					}
					return strings.Repeat("a", 32) + "\n" + fmt.Sprintf(`{"address":"127.0.0.1:12345","pid":41,"started_at":%q}`, stamp), nil
				case strings.Contains(script, "/dev/tcp/"):
					if posts.Load() != 1 || !strings.Contains(script, "InvocationID") || !strings.Contains(script, "MainPID") {
						t.Fatal("unbound probe")
					}
					if scenario == "trust lost" {
						lost = true
						return "", limavm.ErrTrust
					}
					if scenario == "probe failed" {
						return "", io.ErrUnexpectedEOF
					}
					if scenario == "failed journal" {
						r.file.Close()
					}
					probed.Store(true)
				case strings.Contains(script, "touch release"):
					released.Store(true)
				case strings.Contains(script, "systemctl stop"):
					if !strings.Contains(script, "Description") || !strings.Contains(script, r.unit) {
						t.Error("unverified unit stop")
					}
					if strings.Contains(script, "cgroup.procs") && !strings.Contains(script, bootDrain) {
						t.Fatal("cleanup ignores nested command groups")
					}
					stopped = true
					if scenario == "stop failed" {
						return "", io.ErrClosedPipe
					}
				case strings.Contains(script, "rm -f agent.key"):
					scrubbed = true
				case strings.Contains(script, "rm -rf -- "+r.dir):
					removed = true
				case strings.Contains(script, "ActiveState"):
				default:
					t.Fatalf("unexpected script %s", script)
				}
				return "", nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if scenario == "restart uncertain" {
				r.recovery = 4 * time.Second
				actions, observations := 0, 0
				r.requestReboot = func(context.Context) (bool, error) {
					actions++
					if !probed.Load() {
						t.Error("disruption before independent probe")
					}
					return false, io.EOF
				}
				ssh := r.ssh
				r.ssh = func(ctx context.Context, script string, input io.Reader) (string, error) {
					if actions > 0 {
						observations++
						if observations != 1 || !strings.Contains(script, "marker") || !strings.Contains(script, "/proc/sys/kernel/random/boot_id") {
							t.Fatalf("guest operation before confirmation: %s", script)
						}
						return "", limavm.ErrTrust
					}
					if strings.Contains(script, "sync ") && !strings.Contains(script, "tar -xf") {
						return "", nil
					}
					return ssh(ctx, script, input)
				}
				err := r.exercise(ctx, ctx, ctx, &delivery{revision: "test"})
				if err == nil || actions != 1 || observations != 1 || posts.Load() != 1 || !closed || released.Load() || stopped || scrubbed || removed || waits.Load() != 0 {
					t.Fatalf("uncertain restart: err=%v actions=%d observations=%d posts=%d closed=%t released=%t stopped=%t scrubbed=%t removed=%t waits=%d", err, actions, observations, posts.Load(), closed, released.Load(), stopped, scrubbed, removed, waits.Load())
				}
				return
			}
			err = r.exercise(ctx, ctx, ctx, &delivery{revision: "test"})
			success := scenario == "success"
			launched := scenario != "lost launch"
			submitted := launched && scenario != "wrong time" && scenario != "replacement"
			waited := success || scenario == "wrong outcome" || scenario == "stop failed" || strings.HasPrefix(scenario, "tunnel ")
			if (err == nil) != success {
				t.Errorf("expected success %t, got %v", success, err)
			}
			if closed != launched || stopped != (!lost) || scrubbed != (!lost) || removed != success {
				t.Errorf("cleanup: tunnel closed %t, stopped %t, scrubbed %t, removed %t", closed, stopped, scrubbed, removed)
			}
			if posts.Load() > 1 || (posts.Load() == 1) != submitted || released.Load() != (submitted && scenario != "trust lost") {
				t.Errorf("submissions %d, gate released %t", posts.Load(), released.Load())
			}
			if waits.Load() > 1 || (waits.Load() == 1) != waited {
				t.Errorf("waits %d", waits.Load())
			}
			if scenario == "failed journal" && !errors.Is(err, os.ErrClosed) {
				t.Errorf("journal error %v", err)
			}
			if success {
				data, err := os.ReadFile(r.file.Name())
				if err != nil {
					t.Fatal(err)
				}
				for _, event := range []string{"case", "guest", "service", "initial", "workload", "probe", "release", "outcome", "cleanup"} {
					if !strings.Contains(string(data), `"event":"`+event+`"`) {
						t.Error("missing", event)
					}
				}
			}
		})
	}
}

// TestRehearsalEarlyWait checks that a fast running reply cannot cause a busy loop.
func TestRehearsalEarlyWait(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	synctest.Test(t, func(t *testing.T) {
		r := &rehearsal{rebootRun: testJournal(t)}
		defer r.file.Close()
		r.workload.RequestID = "request-1"
		start := time.Now()
		calls := 0
		tr := streamTransport(func(*http.Request) (*http.Response, error) {
			calls++
			body := rebootRunning
			if calls == 2 {
				if time.Since(start) < pollInterval {
					t.Error("immediate retry after short wait")
				}
				body = rebootProcessPrefix + `"state":"finished","finished_at":"2026-01-01T00:00:03Z","outcome":"exited","exit_code":6}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		var err error
		r.api, err = client.New("https://fixture", client.WithHTTPClient(&http.Client{Transport: tr}))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.wait(t.Context(), "process-1"); err != nil {
			t.Fatal(err)
		}
	})
}

// TestRehearsalJournalAlias checks checkout containment on case-insensitive volumes.
func TestRehearsalJournalAlias(t *testing.T) {
	covers(t, "QA-1", "ADR 0047")
	root, err := filepath.Abs(contractRoot)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root)))
	alt, err := os.Stat(alias)
	if errors.Is(err, os.ErrNotExist) || alias == root {
		t.Skip("no alternate case alias")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(original, alt) {
		t.Skip("case variants name different directories")
	}
	for _, dir := range []string{alias, filepath.Join(alias, "acceptance")} {
		if err := validateRehearsal("fixture", "bundle", filepath.Join(dir, "journal")); err == nil {
			t.Errorf("accepted checkout alias %s", dir)
		}
	}
}
