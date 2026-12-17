package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/internal/state"
)

// lockedBuffer is a bytes.Buffer that the agent and the test can use at the
// same time.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// writeConfig writes a developer mode configuration that uses port 0 and a
// state location inside a new directory. It returns the file and the state
// location.
func writeConfig(t *testing.T, extra string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.json")
	content := `{"listen": "127.0.0.1:0", "state_dir": "state"` + extra + `}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, filepath.Join(dir, "state")
}

// waitForListenFile polls until the agent has written listen.json.
func waitForListenFile(t *testing.T, layout state.Layout) state.ListenInfo {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(layout.ListenFile())
		if err == nil {
			var info state.ListenInfo
			if err := json.Unmarshal(data, &info); err != nil {
				t.Fatalf("listen.json = %q: %v", data, err)
			}
			return info
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("listen.json did not appear")
	return state.ListenInfo{}
}

func TestRunServesUntilCancelled(t *testing.T) {
	path, stateDir := writeConfig(t, `, "surprise": 1`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr lockedBuffer
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{ConfigPath: path, Dev: true, Stderr: &stderr}) }()

	layout := state.NewLayout(stateDir)
	info := waitForListenFile(t, layout)
	if info.PID != os.Getpid() {
		t.Errorf("pid = %d, want %d", info.PID, os.Getpid())
	}
	response, err := http.Get("http://" + info.Address + "/v1/agent")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("GET /v1/agent = %d, want 200", response.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v after cancellation, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	checkStateOwnership(t, layout)
	if _, err := net.DialTimeout("tcp", info.Address, time.Second); err == nil {
		t.Error("the port still accepts connections after Run returned")
	}
	for _, want := range []string{
		`"msg":"agent starting"`,
		`"msg":"developer mode: authentication and encryption are off"`,
		`"msg":"unknown setting ignored","setting":"surprise"`,
		`"msg":"serving","address":"` + info.Address + `"`,
		`"msg":"agent stopped"`,
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("log does not contain %s:\n%s", want, stderr.String())
		}
	}
}

func TestRunFailsWhenAddressIsTaken(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.json")
	content := `{"listen": "` + taken.Addr().String() + `", "state_dir": "state"}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr lockedBuffer
	err = Run(t.Context(), Options{ConfigPath: path, Dev: true, Stderr: &stderr})
	if err == nil || !strings.Contains(err.Error(), "listen on "+taken.Addr().String()) {
		t.Errorf("error = %v, want a listen error", err)
	}
	layout := state.NewLayout(filepath.Join(dir, "state"))
	checkStateOwnership(t, layout)
	if _, statErr := os.Stat(layout.ListenFile()); !os.IsNotExist(statErr) {
		t.Errorf("listen.json exists although the agent never served (stat error: %v)", statErr)
	}
}

// Even a failed bind can leave background work running after Run returns.
func checkStateOwnership(t *testing.T, layout state.Layout) {
	t.Helper()
	t.Cleanup(func() {
		if unlockState == nil {
			t.Fatal("Run did not retain the state lock")
		}
		unlockState()
		unlockState = nil
		unlock, err := state.Lock(layout.AgentLock())
		if err != nil {
			t.Fatalf("reacquiring state lock after release: %v", err)
		}
		unlock()
	})
	unlock, err := state.Lock(layout.AgentLock())
	if err == nil {
		unlock()
		t.Fatal("state lock free after Run returned")
	}
	if err != state.ErrLocked {
		t.Fatalf("state lock: %v, want contention", err)
	}
}
