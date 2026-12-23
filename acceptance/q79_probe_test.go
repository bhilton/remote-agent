//go:build q79_experiment && !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// TestQ79Continuity measures submission recovery at a fixed HTTPS origin.
func TestQ79Continuity(t *testing.T) {
	covers(t, "SEC-5", "SEC-6", "PROC-2", "REL-4", "PLAT-4", "OPS-4")
	for _, name := range []string{"same", "restart", "reassigned", "shared", "renewal", "recovery-shared", "recovery-separate", "unsent-shared", "unsent-separate", "damaged-shared", "damaged-separate"} {
		t.Run(name, func(t *testing.T) {
			s := provision(t)
			cfg := s.config(t)
			opts := append(s.settings(), portableContainment)
			a := startWithCredentials(t, cfg, opts...)
			q79Pin(t, a, cfg, s.agent, false, "normal", true)
			separate := name == "shared" || name == "reassigned" || strings.HasSuffix(name, "-separate")
			damaged := strings.HasPrefix(name, "damaged-")
			mark := filepath.Join(t.TempDir(), "marks")
			argv := steps("mark:"+mark, "exit:0")
			change := func(id string) *Agent {
				restart := name != "same" && name != "renewal"
				if restart {
					a.Stop()
				}
				if damaged {
					if err := os.Remove(filepath.Join(a.StateDir, "processes", id, "request.json")); err != nil {
						t.Fatal(err)
					}
				}
				leaf := s.agent
				if name == "reassigned" || name == "renewal" {
					leaf = issue(t, s.agentCA, "agent", x509.ExtKeyUsageServerAuth, 0)
					putPEM(t, s.dir, "agent.crt", leaf.PEM)
					putPEM(t, s.dir, "agent.key", leaf.KeyPEM)
				}
				b := a
				mode := "normal"
				if restart {
					settings := append(opts, withSetting("listen", a.Listen.Address))
					if separate {
						settings = append(settings, withSetting("state_dir", "other"))
					}
					if damaged || strings.HasPrefix(name, "recovery-") || strings.HasPrefix(name, "unsent-") {
						mode = "recovery"
						settings = append(settings, withSetting("boot_mode", mode))
					}
					b = startWithCredentials(t, cfg, settings...)
				}
				if b.BaseURL != a.BaseURL || (a.StateDir != b.StateDir) != separate {
					t.Fatal("unexpected origin or state")
				}
				if leaf != s.agent {
					q79Pin(t, b, cfg, s.agent, true, mode, true)
				}
				q79Pin(t, b, cfg, leaf, false, mode, !damaged || separate)
				return b
			}
			if damaged {
				first := startProcess(t, a, client.StartRequest{RequestID: "original", Argv: argv})
				q79Check(t, a, first.ID, "original", mark, 1)
				b := change(first.ID)
				fresh, created, err := b.Client.StartProcess(t.Context(), client.StartRequest{RequestID: "fresh", Argv: argv}, client.ProcessOptions{Wait: true, WaitTimeout: 5 * time.Second})
				if !separate {
					requireErrorCode(t, err, 503, "request_index_incomplete")
					requireLocal(t, mark, "run\n")
					t.Log("fresh POST 503 request_index_incomplete, marks=1")
				} else {
					if err != nil || !created {
						t.Fatalf("fresh POST: %v created=%v", err, created)
					}
					t.Log("fresh POST 201")
					q79Check(t, b, fresh.ID, "fresh", mark, 2)
				}
				return
			}
			q79Replay(t, s, a, argv, mark, strings.HasPrefix(name, "unsent-"), separate, change)
		})
	}
}

func q79Pin(t *testing.T, a *Agent, cfg *tls.Config, leaf *certificate, mismatch bool, mode string, complete bool) {
	pinned := cfg.Clone()
	hash := pinAgent(pinned, leaf.Cert)
	h := &http.Client{Transport: newCheckedTransport(t, pinned, 5*time.Second)}
	defer h.CloseIdleConnections()
	c, err := client.New(a.BaseURL, client.WithHTTPClient(h))
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.Agent(t.Context())
	if mismatch {
		if !errors.Is(err, errAgentMismatch) {
			t.Fatalf("expected pin rejection: %v", err)
		}
		t.Logf("%s rejected pin %.12s", a.BaseURL, hash)
		return
	}
	if err != nil || info.BootMode != mode || info.RequestIndexComplete != complete {
		t.Fatalf("agent: %+v %v", info, err)
	}
	t.Logf("%s accepted pin %.12s boot_mode=%s request_index_complete=%v", a.BaseURL, hash, info.BootMode, info.RequestIndexComplete)
}

func q79Check(t *testing.T, a *Agent, id, rid, mark string, n int) {
	if n == 0 {
		requireNothingRan(t, a, mark)
		t.Log("records=0 marks=0")
		return
	}
	requireExited(t, waitFinished(t, a, id), 0)
	all, err := a.Client.Processes(t.Context(), client.ProcessFilter{})
	if err != nil || len(all) != 1 || all[0].ID != id || all[0].RequestID != rid {
		t.Fatalf("processes: %+v %v", all, err)
	}
	requireLocal(t, mark, strings.Repeat("run\n", n))
	t.Logf("request=%s id=%q records=%d marks=%d", rid, id, len(all), n)
}

// Only the harness sees the first result. Feed the reset into the controller
// after the switch so timing cannot select which agent gets the retry.
const q79Python = `
import json, sys, uuid
from pathlib import Path
import controller, processes
origin, directory, unsent, *argv = sys.argv[1:]
root = Path(directory)
rid = str(uuid.uuid4())

def connect():
    return controller._connect(origin, root/"agent-ca.crt", root/"client.crt", root/"client.key", 5, 65)

class Probe:
    body = None
    status = None
    def urlopen(self, method, path, **kwargs):
        assert method == "POST"
        body = kwargs["body"]
        assert json.loads(body)["request_id"] == rid
        if self.body is None:
            assert path == "/v1/processes?wait=finished&timeout=60&include_output=true"
            self.body = body
            pid, status = "", 0
            with connect() as pool:
                if unsent == "false":
                    with pool.urlopen(method, path, **kwargs) as response:
                        status = response.status
                        record = response.json()
                        assert status == 201 and record["state"] == "finished", record
                        pid = processes.identity(record, rid, "")
            print(json.dumps(dict(rid=rid,id=pid,status=status)),flush=True)
            assert input() == "retry"
            raise ConnectionResetError("Q79 injection")
        assert path == "/v1/processes?include_output=true"
        assert body == self.body and self.status is None
        self.pool = connect()
        response = self.pool.urlopen(method, path, **kwargs)
        self.status = response.status
        return response

probe = Probe()
record = processes.start(probe, rid, argv, timeout=5)
probe.pool.close()
print(json.dumps(dict(rid=rid,id=processes.identity(record,rid,""),status=probe.status)),flush=True)
`

func q79Replay(t *testing.T, s *tlsSetup, a *Agent, argv []string, mark string, unsent, separate bool, change func(string) *Agent) {
	ctx, cancel := context.WithTimeout(t.Context(), processTimeout)
	defer cancel()
	args := []string{"run", "--locked", "python", "-c", q79Python, a.BaseURL, s.dir, fmt.Sprint(unsent)}
	cmd := exec.CommandContext(ctx, "uv", append(args, argv...)...)
	cmd.Dir = filepath.Join("..", "examples", "controller")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		cancel()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	decoder := json.NewDecoder(out)
	type reply struct {
		RID, ID string
		Status  int
	}
	var first, retry reply
	if err := decoder.Decode(&first); err != nil {
		t.Fatal(err)
	}
	t.Logf("initial POST status=%d unsent=%v", first.Status, unsent)
	count := 1
	if unsent {
		count = 0
	}
	if first.RID == "" || (first.ID == "") != unsent || first.Status != 201*count {
		t.Fatalf("initial: %+v", first)
	}
	q79Check(t, a, first.ID, first.RID, mark, count)
	b := change(first.ID)
	if _, err := fmt.Fprintln(in, "retry"); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&retry); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Logf("retry POST status=%d identical body, include_output=true, no wait", retry.Status)
	want := 200
	if separate || unsent {
		want = 201
		count++
	}
	if retry.RID != first.RID || retry.ID == "" || retry.Status != want || (retry.ID == first.ID) != (want == 200) {
		t.Fatalf("first=%+v retry=%+v", first, retry)
	}
	q79Check(t, b, retry.ID, retry.RID, mark, count)
}

// TestQ79Disconnect checks the unchanged CLI over a dropped waiting POST.
func TestQ79Disconnect(t *testing.T) {
	covers(t, "SEC-5", "SEC-6", "PROC-2", "REL-4", "PLAT-4", "OPS-4")
	for _, name := range []string{"shared", "separate"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), processTimeout)
			defer cancel()
			s := provision(t)
			cfg := s.config(t)
			opts := append(s.settings(), portableContainment)
			a := startWithCredentials(t, cfg, opts...)
			q79Pin(t, a, cfg, s.agent, false, "normal", true)
			gate := newGate(t)
			root := t.TempDir()
			mark := filepath.Join(root, "mark")
			args := []string{"run", "--locked", "controller.py", "--agent", a.BaseURL,
				"--ca", filepath.Join(s.dir, "agent-ca.crt"), "--cert", filepath.Join(s.dir, "client.crt"),
				"--key", filepath.Join(s.dir, "client.key"), "--results", filepath.Join(root, "results"),
				"--submission-recovery-timeout", "30", "--"}
			cmd := exec.CommandContext(ctx, "uv", append(args, steps("mark:"+mark, "await:"+gate.path, "exit:0")...)...)
			cmd.Dir = filepath.Join("..", "examples", "controller")
			var out strings.Builder
			var diag lockedBuffer
			cmd.Stdout, cmd.Stderr = &out, &diag
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var runErr error
			go func() { runErr = cmd.Wait(); close(done) }()
			defer func() { cancel(); <-done }()
			until := func(ready func() bool) {
				t.Helper()
				for !ready() {
					select {
					case <-done:
						t.Fatalf("early exit %v %s", runErr, diag.String())
					case <-ctx.Done():
						t.Fatalf("timeout %s", diag.String())
					case <-time.After(pollInterval):
					}
				}
			}
			until(func() bool { return exists(mark) })
			all, err := a.Client.Processes(ctx, client.ProcessFilter{})
			if err != nil || len(all) != 1 {
				t.Fatalf("original %+v %v", all, err)
			}
			original := waitRunning(t, a, all[0].ID)
			if original.State != client.StateRunning || original.RequestID == "" {
				t.Fatalf("original %+v", original)
			}
			requireLocal(t, mark, "run\n")
			t.Logf("killing agent while request=%s process=%s running, marks=1", original.RequestID, original.ID)
			a.Kill()
			until(func() bool { return strings.Contains(diag.String(), "submission backoff") })
			gate.open()
			// Independent state cannot answer a lookup for the original process.
			journal := filepath.Join(a.StateDir, "processes", original.ID, "runner.ndjson")
			until(func() bool {
				data, err := os.ReadFile(journal)
				if err != nil {
					t.Fatal(err)
				}
				for line := range strings.Lines(string(data)) {
					var event struct {
						Event, Outcome string
						Exit           *int `json:"exit_code"`
					}
					if strings.HasSuffix(line, "\n") && json.Unmarshal([]byte(line), &event) == nil && event.Event == "finished" {
						if event.Outcome != "exited" || event.Exit == nil || *event.Exit != 0 {
							t.Fatal(line)
						}
						t.Logf("original %s", line)
						return true
					}
				}
				return false
			})
			opts = append(opts, withSetting("listen", a.Listen.Address), withSetting("boot_mode", "recovery"))
			n := 1
			if name == "separate" {
				opts = append(opts, withSetting("state_dir", "other"))
				n++
			}
			b := startWithCredentials(t, cfg, opts...)
			if b.BaseURL != a.BaseURL || (a.StateDir != b.StateDir) != (n == 2) {
				t.Fatal("unexpected origin or state")
			}
			q79Pin(t, b, cfg, s.agent, false, "recovery", true)
			<-done
			t.Log(diag.String(), out.String())
			var result struct {
				ID, Outcome string
				RequestID   string `json:"request_id"`
			}
			if runErr != nil || !strings.Contains(diag.String(), "submission recovered") || json.Unmarshal([]byte(out.String()), &result) != nil || result.Outcome != "exited" || result.ID == "" || result.RequestID != original.RequestID || (result.ID == original.ID) != (n == 1) {
				t.Fatalf("unexpected result %v %+v", runErr, result)
			}
			q79Check(t, b, result.ID, result.RequestID, mark, n)
		})
	}
}
