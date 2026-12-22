//go:build linux

package acceptance

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

const runtimeUnits = "/run/systemd/system"

type testService struct {
	name, config, state string
	tls                 *tls.Config
}

func serviceOverride(binary, config string) (string, error) {
	// systemd expands specifiers and environment variables even in quotes.
	for _, path := range []string{binary, config} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\"\\%$\n\r\x00") {
			return "", fmt.Errorf("unsafe ExecStart path %q", path)
		}
	}
	return fmt.Sprintf("[Service]\nExecStart=\nExecStart=%q serve --config %q\n", binary, config), nil
}

func installTestService(t *testing.T) *testService {
	if os.Geteuid() != 0 {
		t.Fatal("systemd test requires root")
	}
	data, err := os.ReadFile(filepath.Join(contractRoot, servicePath))
	if err != nil {
		t.Fatal(err)
	}
	creds := provision(t)
	config, state := writeConfig(t, creds.settings()...)
	s := &testService{name: "remote-agent-test-" + rand.Text() + ".service", config: config, state: state, tls: creds.config(t)}
	override, err := serviceOverride(agentBinary, config)
	if err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(runtimeUnits, s.name)
	dir := unit + ".d"
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := cleanupContext(t)
		defer cancel()
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
		if _, err := systemctl(ctx, startTimeout, "daemon-reload"); err != nil {
			t.Error(err)
		}
	})
	if err := os.WriteFile(filepath.Join(dir, "override.conf"), []byte(override), 0644); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(unit, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := cleanupContext(t)
		defer cancel()
		s.cleanup(t, ctx)
		if err := os.Remove(unit); err != nil {
			t.Error(err)
		}
	})
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatalf("installing unit: write %v, close %v", err, closeErr)
	}
	mustSystemctl(t, "daemon-reload")
	return s
}

// A case can deliberately request a near-zero observation timeout. Cleanup
// uses the default budgets under cleanupContext so it can still stop the
// root service, drain its cgroup and reload the manager.
func systemctl(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	w := observeOnce(ctx, 0, timeout)
	defer w.cancel()
	out, err := exec.CommandContext(w.ctx, "systemctl", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("systemctl %v (%s): %w: %s", args, w, err, out)
	}
	return string(out), nil
}

func mustSystemctl(t *testing.T, args ...string) string {
	t.Helper()
	timeout := startup.or(startTimeout)
	if args[0] == "stop" {
		timeout = shutdown.or(exitTimeout)
	}
	out, err := systemctl(caseContext(t), timeout, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *testService) check(t *testing.T, want map[string]string) {
	t.Helper()
	args := []string{"show", "--all", s.name}
	for key := range want {
		args = append(args, "--property="+key)
	}
	got := map[string]string{}
	for line := range strings.Lines(mustSystemctl(t, args...)) {
		key, val, _ := strings.Cut(strings.TrimSpace(line), "=")
		got[key] = val
	}
	for key, val := range want {
		if got[key] != val {
			t.Fatalf("%s: expected %s=%s, got %v", s.name, key, val, got)
		}
	}
}

func (s *testService) start(t *testing.T) *Agent {
	s.check(t, map[string]string{
		"FragmentPath": filepath.Join(runtimeUnits, s.name),
		"DropInPaths":  filepath.Join(runtimeUnits, s.name+".d", "override.conf"),
		"User":         "root", "Delegate": "yes", "KillMode": "process", "Restart": "on-failure", "RestartUSec": "5s",
	})
	mustSystemctl(t, "start", s.name)
	return s.connect(t, ListenFile{})
}

func (s *testService) replace(t *testing.T, event string, previous ListenFile) *Agent {
	s.check(t, map[string]string{"MainPID": strconv.Itoa(previous.PID), "ActiveState": "active"})
	switch event {
	case "restart":
		mustSystemctl(t, "restart", s.name)
	case "stop-start":
		mustSystemctl(t, "stop", s.name)
		s.check(t, map[string]string{"ActiveState": "inactive", "MainPID": "0"})
		mustSystemctl(t, "start", s.name)
	case "kill-main":
		mustSystemctl(t, "kill", "--kill-whom=main", "--signal=SIGKILL", s.name)
	default:
		t.Fatalf("unknown service event %q", event)
	}
	return s.connect(t, previous)
}

func (s *testService) listen(t *testing.T, previous ListenFile) ListenFile {
	path := filepath.Join(s.state, "agent", "listen.json")
	w := observe(caseContext(t), time.Now(), *startup, startTimeout)
	defer w.cancel()
	var last ListenFile
	var err error
	for w.next() {
		last, err = readListenFile(t, path)
		if err == nil && last.replaces(previous) && !w.expired() {
			return last
		}
	}
	t.Fatalf("waiting for %s replacement of %+v (%s), last %+v: %v", s.name, previous, w, last, err)
	return ListenFile{}
}

func (s *testService) connect(t *testing.T, previous ListenFile) *Agent {
	listen := s.listen(t, previous)
	s.check(t, map[string]string{"ActiveState": "active", "MainPID": strconv.Itoa(listen.PID), "ControlGroup": "/system.slice/" + s.name})
	a := &Agent{t: t, ConfigPath: s.config, StateDir: s.state, Listen: listen, stderr: &lockedBuffer{limit: agentStderrLimit}}
	a.connect(s.tls)
	info, err := a.Client.Agent(caseContext(t))
	if err != nil || !readyForWork(info, client.ContainmentCgroup) {
		if previous.PID == 0 {
			t.Fatalf("service not ready: %+v (%v)", info, err)
		}
		// A degraded replacement can still supply the process evidence.
		t.Errorf("replacement service not ready: %+v (%v)", info, err)
	}
	return a
}

// KillMode=process can leave a populated cgroup even for an inactive unit.
// Use only this random unit's cgroup, never a potentially recycled PID.
func (s *testService) cleanup(t *testing.T, ctx context.Context) {
	if _, err := systemctl(ctx, exitTimeout, "stop", s.name); err != nil {
		t.Error(err)
	}
	group := filepath.Join("/sys/fs/cgroup/system.slice", s.name)
	w := observe(ctx, time.Now(), 0, exitTimeout)
	defer w.cancel()
	for w.next() {
		data, err := os.ReadFile(filepath.Join(group, "cgroup.events"))
		if os.IsNotExist(err) || strings.Contains(string(data), "populated 0\n") {
			return
		}
		if err != nil {
			t.Error(err)
			return
		}
		if w.attempts == 1 {
			if err := os.WriteFile(filepath.Join(group, "cgroup.kill"), []byte("1"), 0600); err != nil && !os.IsNotExist(err) {
				t.Error(err)
			}
		}
	}
	t.Errorf("could not verify empty cgroup %s (%s)", group, w)
}

func (s *testService) process(t *testing.T, pid int, subgroup string) (int, uint64) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	group, err := os.ReadFile(filepath.Join(dir, "cgroup"))
	if err != nil || strings.TrimSpace(string(group)) != "0::/system.slice/"+s.name+subgroup {
		t.Fatalf("pid %d outside %s: %q (%v)", pid, s.name, group, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		t.Fatal(err)
	}
	parent, ticks, err := liveProcess(string(data))
	if err != nil {
		t.Fatalf("pid %d: %v", pid, err)
	}
	return parent, ticks
}

func liveProcess(stat string) (int, uint64, error) {
	// comm can itself contain spaces and parentheses. State, parent and
	// start time are fields 3, 4 and 22 after accounting for comm.
	end := strings.LastIndexByte(stat, ')')
	fields := strings.Fields(stat[end+1:])
	if end < 0 || len(fields) < 20 || len(fields[0]) != 1 || !strings.Contains("RSDTtWPI", fields[0]) {
		return 0, 0, fmt.Errorf("expected live process, stat %q", stat)
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, err
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	return parent, ticks, err
}

func (s *testService) workload(t *testing.T, pid int, id string) string {
	runner, childStart := s.process(t, pid, "/command-"+id)
	_, runnerStart := s.process(t, runner, "")
	return fmt.Sprintf("%d:%d/%d:%d", runner, runnerStart, pid, childStart)
}

func TestServiceOverride(t *testing.T) {
	covers(t, "ADR 0048")
	got, err := serviceOverride("/package [1]/remote-agent", "/private dir/config")
	if err != nil || got != `[Service]
ExecStart=
ExecStart="/package [1]/remote-agent" serve --config "/private dir/config"
` {
		t.Fatalf("override %q: %v", got, err)
	}
	for _, path := range []string{"relative", "/%n", "/$HOME", "/quote\"", "/line\n", "/escape\\"} {
		if _, err := serviceOverride(path, "/config"); err == nil {
			t.Errorf("accepted binary %q", path)
		}
		if _, err := serviceOverride("/binary", path); err == nil {
			t.Errorf("accepted config %q", path)
		}
	}
}

func TestServiceProcessIdentity(t *testing.T) {
	covers(t, "REL-4")
	stat := "42 (name ) with space) S 17 " + strings.Repeat("0 ", 17) + "8192 1000"
	parent, start, err := liveProcess(stat)
	if err != nil || parent != 17 || start != 8192 {
		t.Fatalf("parent %d, ticks %d: %v", parent, start, err)
	}
	for _, bad := range []string{"", "1 (short) S", strings.Replace(stat, " S ", " Z ", 1), strings.Replace(stat, "8192", "?", 1)} {
		if _, _, err := liveProcess(bad); err == nil {
			t.Errorf("accepted stat %q", bad)
		}
	}
}
