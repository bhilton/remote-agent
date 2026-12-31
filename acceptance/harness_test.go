package acceptance

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

var agentBinary, helperBinary string

type releaseCandidate struct {
	enabled               bool
	agent, wheel, version string
}

var candidate releaseCandidate

func (c releaseCandidate) checkAgent(info *client.AgentInfo) error {
	if c.enabled && (info.Version != c.version || info.OS != runtime.GOOS || info.Arch != runtime.GOARCH) {
		return fmt.Errorf("candidate agent mismatch: got %q %s/%s, want %q %s/%s", info.Version, info.OS, info.Arch, c.version, runtime.GOOS, runtime.GOARCH)
	}
	return nil
}

func setPrograms(dir string) {
	agentBinary = filepath.Join(dir, "remote-agent")
	helperBinary = filepath.Join(dir, "testprog")
	if runtime.GOOS == "windows" {
		agentBinary += ".exe"
		helperBinary += ".exe"
	}
}

const (
	// startTimeout is how long an agent gets to start serving. It is long
	// because a hosted CI machine can take seconds to start a new binary.
	startTimeout = 30 * time.Second
	// exitTimeout is how long an agent gets to exit after it was asked to,
	// or when it is expected to refuse to start.
	exitTimeout = 30 * time.Second
	// pollInterval is the pause between two looks at something being
	// waited for.
	pollInterval = 20 * time.Millisecond
)

// Agent is one running agent started by the suite.
//
// Stop and Kill apply only to agents started directly by the harness.
// The systemd fixture controls the lifetime of service agents.
type Agent struct {
	// InstanceID identifies the serving lifetime inspected at startup.
	InstanceID string
	// ConfigPath is the agent's configuration file.
	ConfigPath string
	// StateDir is the agent's state location.
	StateDir string
	// Listen is the content of the listen.json the agent wrote.
	Listen ListenFile
	// BaseURL is where the agent's API is reached.
	BaseURL string
	// Client calls the agent. Every response it receives is checked against
	// the OpenAPI document.
	Client *client.Client
	// HTTP sends requests that the client package has no call for. Its
	// responses are checked against the OpenAPI document too.
	HTTP *http.Client

	t      *testing.T
	cmd    *exec.Cmd
	stderr *lockedBuffer
	exited chan struct{}
}

// ListenFile is the documented content of state/agent/listen.json.
type ListenFile struct {
	Address   string    `json:"address"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// startAgent starts an agent in developer mode with its own configuration
// file, a state location of its own and a port chosen by the operating
// system. It returns once the agent answers GET /v1/agent. The agent is
// stopped when the case ends.
func startAgent(t *testing.T, opts ...setupOption) *Agent {
	t.Helper()
	return startWithCredentials(t, nil, opts...)
}

// startWithCredentials uses developer mode only when the case supplies no TLS client.
func startWithCredentials(t *testing.T, cfg *tls.Config, opts ...setupOption) *Agent {
	t.Helper()
	return startBinary(t, agentBinary, cfg, nil, opts...)
}

func startBinary(t *testing.T, executable string, cfg *tls.Config, env []string, opts ...setupOption) *Agent {
	t.Helper()
	return startBinaryIn(t, "", executable, cfg, env, opts...)
}

// Set the agent's directory without changing the test process's directory.
func startBinaryIn(t *testing.T, cwd, executable string, cfg *tls.Config, env []string, opts ...setupOption) *Agent {
	t.Helper()
	ctx := caseContext(t)
	configPath, stateDir := writeConfig(t, opts...)
	a := &Agent{
		ConfigPath: configPath,
		StateDir:   stateDir,
		t:          t,
		stderr:     &lockedBuffer{limit: agentStderrLimit},
		exited:     make(chan struct{}),
	}
	args := []string{"serve", "--config", configPath}
	if cfg == nil {
		args = append(args, "--dev")
	}
	a.cmd = exec.Command(executable, args...)
	a.cmd.Dir = cwd
	a.cmd.Env = env
	a.cmd.Stderr = a.stderr
	previous, err := readListenFile(t, filepath.Join(stateDir, "agent", "listen.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading listen.json before launch: %v", err)
	}
	if err := a.cmd.Start(); err != nil {
		t.Fatalf("starting the agent: %v", err)
	}
	go func() {
		_ = a.cmd.Wait()
		close(a.exited)
	}()
	t.Cleanup(func() {
		ctx, cancel := cleanupContext(t)
		defer cancel()
		a.stop(ctx)
	})

	a.Listen = a.waitForListenFile(ctx, previous)
	a.connect(cfg)
	return a
}

func (a *Agent) connect(cfg *tls.Config) {
	t := a.t
	t.Helper()
	scheme := "https://"
	if cfg == nil {
		scheme = "http://"
	}
	a.BaseURL = scheme + reachableAddress(t, a.Listen.Address)
	a.HTTP = &http.Client{Transport: newCheckedTransport(t, cfg, time.Minute)}
	c, err := client.New(a.BaseURL, client.WithHTTPClient(a.HTTP))
	if err != nil {
		t.Fatal(err)
	}
	a.Client = c
	if err := a.waitForAPI(); err != nil {
		t.Fatal(err)
	}
}

// A PID or port can recur and the clock can move backwards. If every
// field repeats, we cannot distinguish the file from a stale publication.
func (l ListenFile) replaces(previous ListenFile) bool {
	return l.PID > 0 && (l.PID != previous.PID || l.Address != previous.Address || !l.StartedAt.Equal(previous.StartedAt))
}

// waitForListenFile waits until this agent has written listen.json.
func (a *Agent) waitForListenFile(ctx context.Context, previous ListenFile) ListenFile {
	a.t.Helper()
	path := filepath.Join(a.StateDir, "agent", "listen.json")
	w := observe(ctx, time.Now(), *startup, startTimeout)
	defer w.cancel()
	var last any
	for w.next() {
		listen, err := readListenFile(a.t, path)
		last = err
		if err == nil {
			if listen.PID == a.cmd.Process.Pid && listen.replaces(previous) && !w.expired() {
				return listen
			}
			last = listen
		}
		select {
		case <-a.exited:
			a.t.Fatalf("agent exited waiting for %s (%s), last observation %v; stderr:\n%s", path, w, last, a.Stderr())
		default:
		}
	}
	a.t.Fatalf("waiting for %s pid %d (%s), previous %+v, last observation %+v; stderr:\n%s", path, a.cmd.Process.Pid, w, previous, last, a.Stderr())
	return ListenFile{}
}

// readListenFile reads listen.json. It reports an error while the file does not
// exist. The file is renamed into place, so content that does not parse is a
// failure and not a reason to try again.
func readListenFile(t *testing.T, path string) (ListenFile, error) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return ListenFile{}, err
	}
	var listen ListenFile
	if err := json.Unmarshal(data, &listen); err != nil {
		t.Fatalf("%s holds %q, which is not the documented content: %v", path, data, err)
	}
	return listen, nil
}

// waitForAPI waits until the agent answers GET /v1/agent.
func (a *Agent) waitForAPI() error {
	a.t.Helper()
	w := observe(caseContext(a.t), time.Now(), *startup, startTimeout)
	defer w.cancel()
	var err error
	for w.next() {
		var info *client.AgentInfo
		info, err = a.Client.Agent(w.ctx)
		if err == nil && !w.expired() {
			if !info.StartedAt.Equal(a.Listen.StartedAt) {
				return fmt.Errorf("GET %s/v1/agent started_at %s, listen.json started_at %s", a.BaseURL, info.StartedAt, a.Listen.StartedAt)
			}
			// Replacements must independently identify the qualified binary.
			if err := candidate.checkAgent(info); err != nil {
				return err
			}
			a.InstanceID = info.InstanceID
			return nil
		}
	}
	return fmt.Errorf("GET %s/v1/agent (%s): %v; stderr:\n%s", a.BaseURL, w, err, a.Stderr())
}

// Stop asks the agent to stop and waits until its process is gone. It may be
// called more than once.
func (a *Agent) Stop() {
	a.t.Helper()
	a.stop(caseContext(a.t))
}

func (a *Agent) stop(ctx context.Context) {
	a.t.Helper()
	select {
	case <-a.exited:
		return
	default:
	}
	// A connection that the suite opened and never used would hold the agent
	// back: it waits some seconds for a request on a new connection before
	// it closes it. Cases that send requests at the same time leave such
	// connections behind.
	if a.HTTP != nil {
		a.HTTP.CloseIdleConnections()
	}
	// Windows has no way to send an interrupt to another process through
	// os.Process, so Signal fails there and the agent is killed instead.
	if err := a.cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = a.cmd.Process.Kill()
	}
	if err := a.awaitExit(ctx); err != nil {
		a.forceExit()
		a.t.Errorf("stopping agent: %v; stderr:\n%s", err, a.Stderr())
	}
}

func (a *Agent) awaitExit(ctx context.Context) error {
	w := observeOnce(ctx, *shutdown, exitTimeout)
	defer w.cancel()
	select {
	case <-a.exited:
		if !w.expired() {
			return nil
		}
	case <-w.ctx.Done():
	}
	return fmt.Errorf("pid %d did not exit (%s)", a.cmd.Process.Pid, w)
}

func (a *Agent) forceExit() {
	if err := a.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		a.t.Errorf("killing the agent: %v", err)
	}
	ctx, cancel := cleanupContext(a.t)
	defer cancel()
	if err := a.awaitExit(ctx); err != nil {
		a.t.Errorf("after kill: %v; stderr:\n%s", err, a.Stderr())
	}
}

// Kill ends the agent at once, as a crash would: it gets no chance to do
// anything on its way out.
func (a *Agent) Kill() {
	a.t.Helper()
	a.forceExit()
}

// ExitCode returns the exit code of an agent that has been stopped.
func (a *Agent) ExitCode() int {
	a.t.Helper()
	select {
	case <-a.exited:
		return a.cmd.ProcessState.ExitCode()
	default:
		a.t.Fatal("ExitCode was called while the agent is still running")
		return -1
	}
}

// Stderr returns what the agent has written to stderr so far.
func (a *Agent) Stderr() string {
	return a.stderr.String()
}

// reachableAddress turns the address an agent is bound to into one the suite
// can connect to. An agent bound to every interface reports the unspecified
// address, which is reached through the loopback address.
func reachableAddress(t *testing.T, bound string) string {
	t.Helper()
	address, err := netip.ParseAddrPort(bound)
	if err != nil {
		t.Fatalf("listen.json address %q is not an IP address and port: %v", bound, err)
	}
	if address.Addr().IsUnspecified() {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(int(address.Port())))
	}
	return bound
}
