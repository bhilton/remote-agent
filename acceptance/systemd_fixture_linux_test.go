//go:build linux

package acceptance

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/netip"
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
	name, config, state  string
	binary, helper, work string
	account              serviceAccount
	invocation           string
	tls                  *tls.Config
}

func (a serviceAccount) override(binary, config string) (string, error) {
	// systemd expands specifiers and environment variables even in quotes.
	for _, path := range []string{binary, config} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\"\\%$\n\r\x00") {
			return "", fmt.Errorf("unsafe ExecStart path %q", path)
		}
	}
	override := fmt.Sprintf("[Service]\nExecStart=\nExecStart=%q serve --config %q\n", binary, config)
	if a.uid != 0 {
		override += fmt.Sprintf("User=%d\nGroup=%d\n", a.uid, a.gid)
	}
	return override, nil
}

func installTestService(t *testing.T, account serviceAccount) *testService {
	if os.Geteuid() != 0 {
		t.Fatal("systemd test requires root")
	}
	data, err := os.ReadFile(filepath.Join(contractRoot, servicePath))
	if err != nil {
		t.Fatal(err)
	}
	creds := provision(t)
	s := &testService{name: "remote-agent-test-" + rand.Text() + ".service", account: account, tls: creds.config(t)}
	if account.uid == 0 {
		s.binary, s.helper, s.work = agentBinary, helperBinary, t.TempDir()
		s.config, s.state = writeConfig(t, creds.settings()...)
		// systemctl start can return before the agent creates its state directory.
		// Both accounts need it in place for listen to open a confined root.
		if err := os.Mkdir(s.state, 0700); err != nil {
			t.Fatal(err)
		}
	} else {
		s.stage(t, creds)
	}
	// Check after stopping the service, before removing the workspace.
	t.Cleanup(func() {
		gates := []string{"release", "parent.hold", "sibling.hold"}
		for _, child := range newCgroupChildren() {
			gates = append(gates, child.name+".hold")
		}
		for _, gate := range gates {
			if err := serviceGateTimeout(s.work, gate); err != nil {
				t.Error(err)
			}
		}
	})
	override, err := account.override(s.binary, s.config)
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

// check returns the invocation from the same snapshot as the checked properties.
func (s *testService) check(t *testing.T, want map[string]string) string {
	t.Helper()
	args := []string{"show", "--all", s.name}
	if _, checked := want["InvocationID"]; !checked {
		args = append(args, "--property=InvocationID")
	}
	for key := range want {
		args = append(args, "--property="+key)
	}
	got := map[string]string{}
	for line := range strings.Lines(mustSystemctl(t, args...)) {
		key, val, _ := strings.Cut(strings.TrimSpace(line), "=")
		got[key] = val
	}
	for key, val := range want {
		if actual, ok := got[key]; !ok || actual != val {
			t.Fatalf("%s: expected %s=%s, got %v", s.name, key, val, got)
		}
	}
	return got["InvocationID"]
}

func (s *testService) start(t *testing.T) *Agent {
	user, group := "root", ""
	if s.account.uid != 0 {
		user, group = strconv.Itoa(s.account.uid), strconv.Itoa(s.account.gid)
	}
	s.check(t, map[string]string{
		"FragmentPath": filepath.Join(runtimeUnits, s.name),
		"DropInPaths":  filepath.Join(runtimeUnits, s.name+".d", "override.conf"),
		"User":         user, "Group": group, "Delegate": "yes", "KillMode": "process", "Restart": "on-failure", "RestartUSec": "5s",
	})
	mustSystemctl(t, "start", s.name)
	return s.connect(t, ListenFile{})
}

func (s *testService) replace(t *testing.T, event string, previous ListenFile, checkWorkload func()) *Agent {
	s.check(t, map[string]string{"InvocationID": s.invocation, "MainPID": strconv.Itoa(previous.PID), "ActiveState": "active"})
	switch event {
	case "restart":
		mustSystemctl(t, "restart", s.name)
	case "stop-start":
		mustSystemctl(t, "stop", s.name)
		s.check(t, map[string]string{"ActiveState": "inactive", "MainPID": "0"})
		checkWorkload()
		mustSystemctl(t, "start", s.name)
	case "kill-main":
		mustSystemctl(t, "kill", "--kill-whom=main", "--signal=SIGKILL", s.name)
	default:
		t.Fatalf("unknown service event %q", event)
	}
	return s.connect(t, previous)
}

func (s *testService) listen(t *testing.T, previous ListenFile) ListenFile {
	// The ordinary service can replace files inside state with symlinks.
	root, err := os.OpenRoot(s.state)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	w := observe(caseContext(t), time.Now(), *startup, startTimeout)
	defer w.cancel()
	var lastErr error
	for w.next() {
		data, err := root.ReadFile("agent/listen.json")
		if err != nil {
			lastErr = err
			continue
		}
		var listen ListenFile
		if json.Unmarshal(data, &listen) != nil {
			t.Fatal("invalid service listen.json")
		}
		if addr, err := netip.ParseAddrPort(listen.Address); err != nil || !addr.Addr().IsLoopback() {
			t.Fatal("expected loopback listener")
		}
		if listen.replaces(previous) && !w.expired() {
			return listen
		}
	}
	t.Fatalf("waiting for %s replacement (%s), last read error: %v", s.name, w, lastErr)
	return ListenFile{}
}

func (s *testService) connect(t *testing.T, previous ListenFile) *Agent {
	listen := s.listen(t, previous)
	invocation := s.check(t, map[string]string{
		"ActiveState":  "active",
		"MainPID":      strconv.Itoa(listen.PID),
		"ControlGroup": "/system.slice/" + s.name,
	})
	if invocation == "" || invocation == s.invocation {
		t.Fatalf("expected fresh service invocation, got %q", invocation)
	}
	s.invocation = invocation
	s.process(t, listen.PID, "")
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
	if err == nil && (info.Elevated == nil || *info.Elevated != (s.account.uid == 0)) {
		t.Fatalf("wrong elevation for UID %d: %+v", s.account.uid, info)
	}
	if err == nil {
		a.InstanceID = info.InstanceID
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

type serviceProcess struct {
	pid, parent, group, session int
	start                       uint64
	dead                        bool
}

func (s *testService) process(t *testing.T, pid int, subgroup string) serviceProcess {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	group, err := os.ReadFile(filepath.Join(dir, "cgroup"))
	if err != nil || strings.TrimSpace(string(group)) != "0::/system.slice/"+s.name+subgroup {
		t.Fatalf("pid %d outside %s: %q (%v)", pid, s.name, group, err)
	}
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil || !s.account.matches(string(status)) {
		t.Fatalf("pid %d: expected UID %d GID %d: %v", pid, s.account.uid, s.account.gid, err)
	}
	p, err := serviceStat(pid)
	if err != nil || p.dead {
		t.Fatalf("expected live PID %d, got %+v: %v", pid, p, err)
	}
	return p
}

func serviceStat(pid int) (serviceProcess, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return serviceProcess{}, err
	}
	return parseServiceStat(pid, string(data))
}

func parseServiceStat(pid int, stat string) (serviceProcess, error) {
	// comm can itself contain spaces and parentheses. State, parent,
	// group, session and start time are fields 3, 4, 5, 6 and 22.
	end := strings.LastIndexByte(stat, ')')
	fields := strings.Fields(stat[end+1:])
	if end < 0 || len(fields) < 20 || len(fields[0]) != 1 || !strings.Contains("RSDTtWPIZXx", fields[0]) {
		return serviceProcess{}, fmt.Errorf("unexpected process stat %q", stat)
	}
	p := serviceProcess{pid: pid, dead: strings.Contains("ZXx", fields[0])}
	for i, dest := range []*int{&p.parent, &p.group, &p.session} {
		n, err := strconv.Atoi(fields[i+1])
		if err != nil {
			return serviceProcess{}, err
		}
		*dest = n
	}
	var err error
	p.start, err = strconv.ParseUint(fields[19], 10, 64)
	return p, err
}

func TestServiceOverride(t *testing.T) {
	covers(t, "ADR 0048")
	got, err := (serviceAccount{}).override("/package [1]/remote-agent", "/private dir/config")
	if err != nil || got != `[Service]
ExecStart=
ExecStart="/package [1]/remote-agent" serve --config "/private dir/config"
` {
		t.Fatalf("override %q: %v", got, err)
	}
	for _, path := range []string{"relative", "/%n", "/$HOME", "/quote\"", "/line\n", "/escape\\"} {
		if _, err := (serviceAccount{}).override(path, "/config"); err == nil {
			t.Errorf("accepted binary %q", path)
		}
		if _, err := (serviceAccount{}).override("/binary", path); err == nil {
			t.Errorf("accepted config %q", path)
		}
	}
}

func TestServiceProcessIdentity(t *testing.T) {
	covers(t, "REL-4")
	stat := "42 (name ) with space) S 17 42 11 " + strings.Repeat("0 ", 15) + "8192 1000"
	p, err := parseServiceStat(42, stat)
	if err != nil || p != (serviceProcess{pid: 42, parent: 17, group: 42, session: 11, start: 8192}) {
		t.Fatalf("process %+v: %v", p, err)
	}
	if zombie, err := parseServiceStat(42, strings.Replace(stat, " S ", " Z ", 1)); err != nil || !zombie.dead {
		t.Fatalf("zombie %+v: %v", zombie, err)
	}
	for _, bad := range []string{"", "1 (short) S", strings.Replace(stat, " S ", " ? ", 1), strings.Replace(stat, "8192", "?", 1)} {
		if _, err := parseServiceStat(42, bad); err == nil {
			t.Errorf("accepted stat %q", bad)
		}
	}
}

// The outcome can precede runner exit. Observe natural drain before
// emergency cleanup can hide a leaked runner or empty command group.
func (s *testService) requireDrained(t *testing.T, pid int) {
	group := filepath.Join("/sys/fs/cgroup/system.slice", s.name)
	w := observe(caseContext(t), time.Now(), *processLimit, processTimeout)
	defer w.cancel()
	var err error
	for w.next() {
		err = agentAlone(group, pid)
		if err == nil && !w.expired() {
			s.check(t, map[string]string{"MainPID": strconv.Itoa(pid), "ActiveState": "active", "InvocationID": s.invocation})
			return
		}
	}
	t.Fatalf("waiting for %s to drain (%s): %v", s.name, w, err)
}

func agentAlone(group string, pid int) error {
	procs, err := os.ReadFile(filepath.Join(group, "cgroup.procs"))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(procs)) != strconv.Itoa(pid) {
		return fmt.Errorf("expected only agent %d, got %q", pid, procs)
	}
	entries, err := os.ReadDir(group)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return fmt.Errorf("remaining subgroup %q", entry.Name())
		}
	}
	return nil
}
