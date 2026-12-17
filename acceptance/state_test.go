package acceptance

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// A serving agent says where in state/agent/listen.json: the address it is
// bound to, its process ID and its start time.
func TestListenFile(t *testing.T) {
	covers(t, "ADR 0022")
	t.Parallel()
	agent := startAgent(t)

	path := filepath.Join(agent.StateDir, "agent", "listen.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("listen.json = %q: %v", data, err)
	}
	for _, name := range []string{"address", "pid", "started_at"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("listen.json has no %q: %s", name, data)
		}
	}
	// The helper asked for port 0, so the file must name the real port.
	if !strings.HasPrefix(agent.Listen.Address, "127.0.0.1:") || strings.HasSuffix(agent.Listen.Address, ":0") {
		t.Errorf("address = %q, want 127.0.0.1 with the port the operating system chose", agent.Listen.Address)
	}
	if agent.Listen.PID != agent.cmd.Process.Pid {
		t.Errorf("pid = %d, want the agent's process ID %d", agent.Listen.PID, agent.cmd.Process.Pid)
	}
	info, err := agent.Client.Agent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !agent.Listen.StartedAt.Equal(info.StartedAt) {
		t.Errorf("started_at = %s, want the start time GET /v1/agent reports, %s", agent.Listen.StartedAt, info.StartedAt)
	}
	// The file is written under a temporary name and renamed. Nothing of
	// that may stay behind.
	if names := fileNames(t, filepath.Dir(path)); !slices.Equal(names, []string{"agent.lock", "listen.json", "log"}) {
		t.Errorf("state/agent holds %v, want only agent.lock, listen.json and log", names)
	}
}

// An agent that is asked to stop exits with code 0 and leaves listen.json in
// place. Removing the file at exit would be unsafe during an update, when a
// newer agent may already have replaced it.
func TestRequestedStopExitsWithZeroAndKeepsListenFile(t *testing.T) {
	covers(t, "ADR 0019", "ADR 0022")
	if runtime.GOOS == "windows" {
		// The suite has no way to ask a Windows process to stop: os.Process
		// cannot send it an interrupt, so the helper kills the agent there.
		t.Skip("the suite cannot request an orderly stop on Windows")
	}
	t.Parallel()
	agent := startAgent(t)
	agent.Stop()
	if code := agent.ExitCode(); code != 0 {
		t.Errorf("exit code = %d, want 0; stderr:\n%s", code, agent.Stderr())
	}
	path := filepath.Join(agent.StateDir, "agent", "listen.json")
	listen, readErr := readListenFile(t, path)
	if readErr != nil || listen.PID != agent.Listen.PID {
		t.Errorf("listen.json after the stop: present = %v, content = %+v; want it unchanged", readErr == nil, listen)
	}
	if _, err := agent.Client.Agent(context.Background()); err == nil || interrupted(err) {
		t.Errorf("cannot confirm the agent stopped answering: %v", err)
	}
}

// The state location is where the configuration says, resolved against the
// directory of the configuration file and created when it does not exist.
func TestStateLocationIsRelativeToTheConfigurationFile(t *testing.T) {
	covers(t, "OPS-5", "OPS-7")
	t.Parallel()
	configDir := t.TempDir()
	agent := startAgent(t, inConfigDir(configDir), withSetting("state_dir", filepath.Join("var", "agent-state")))
	want := filepath.Join(configDir, "var", "agent-state", "agent", "listen.json")
	if _, err := os.Stat(want); err != nil {
		t.Errorf("listen.json is not at %s: %v", want, err)
	}
	if agent.StateDir != filepath.Join(configDir, "var", "agent-state") {
		t.Errorf("the helper looked in %s", agent.StateDir)
	}
}

// The agent's log is JSON lines in state/agent/log. Every line has time,
// level and msg, and developer mode is obvious in it.
func TestAgentLog(t *testing.T) {
	covers(t, "OPS-3", "ADR 0020", "ADR 0002")
	t.Parallel()
	agent := startAgent(t)

	logDir := filepath.Join(agent.StateDir, "agent", "log")
	names := fileNames(t, logDir)
	if len(names) != 1 || names[0] != "agent-000001.log" {
		t.Fatalf("log directory holds %v, want one file named agent-000001.log", names)
	}
	lines := readLogLines(t, filepath.Join(logDir, names[0]))
	if len(lines) == 0 {
		t.Fatal("the log is empty")
	}
	sawDeveloperMode := false
	for _, line := range lines {
		checkFixedFields(t, line)
		if line["developer_mode"] == true {
			sawDeveloperMode = true
		}
	}
	if !sawDeveloperMode {
		t.Error("no log line says that developer mode is on")
	}

	// In developer mode every line also goes to stderr.
	file, err := os.ReadFile(filepath.Join(logDir, names[0]))
	if err != nil {
		t.Fatal(err)
	}
	if stderr := agent.Stderr(); !strings.HasPrefix(stderr, string(file)) && !strings.HasPrefix(string(file), stderr) {
		t.Errorf("stderr and the log file differ.\nstderr:\n%s\nfile:\n%s", stderr, file)
	}
}

// A new file is started at every agent start. Its sequence number goes on
// from the file before, so the files have an order that is not the clock's.
func TestEveryAgentStartHasItsOwnLogFile(t *testing.T) {
	covers(t, "OPS-3", "ADR 0020")
	t.Parallel()
	configDir := t.TempDir()
	first := startAgent(t, inConfigDir(configDir))
	logDir := filepath.Join(first.StateDir, "agent", "log")
	firstNames := fileNames(t, logDir)
	first.Stop()

	second := startAgent(t, inConfigDir(configDir))
	names := fileNames(t, logDir)
	if len(firstNames) != 1 || len(names) != 2 {
		t.Fatalf("log files after the first start: %v, after the second: %v; want one, then two", firstNames, names)
	}
	if names[0] != firstNames[0] {
		t.Errorf("files are %v; want the first agent's file %s to sort first", names, firstNames[0])
	}
	if names[0] != "agent-000001.log" || names[1] != "agent-000002.log" {
		t.Errorf("files are %v; want the sequence numbers 000001 and then 000002", names)
	}
	if second.Listen.PID == first.Listen.PID {
		t.Errorf("listen.json still names the first agent's process %d", first.Listen.PID)
	}
}

// At seven digits a new name sorts ahead of the older six-digit names.
// Retention and allocation both have to use the number.
func TestLogRetentionAcrossSixDigits(t *testing.T) {
	covers(t, "OPS-3", "ADR 0020")
	t.Parallel()
	configDir := t.TempDir()
	logDir := filepath.Join(configDir, "state", "agent", "log")
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		t.Fatal(err)
	}
	var want []string
	for n := 999991; n <= 1000000; n++ {
		name := fmt.Sprintf("agent-%06d.log", n)
		writeLocal(t, filepath.Join(logDir, name), "{}\n")
		if n > 999991 {
			want = append(want, name)
		}
	}
	startAgent(t, inConfigDir(configDir))
	want = append(want, "agent-1000001.log")
	slices.Sort(want)
	if got := fileNames(t, logDir); !slices.Equal(got, want) {
		t.Errorf("log files = %v, want %v", got, want)
	}
}

// A setting the agent does not know is logged as a warning and otherwise
// ignored, so that a file written for a newer version still starts an older
// one.
func TestUnknownSettingIsLoggedAndIgnored(t *testing.T) {
	covers(t, "OPS-7", "ADR 0019")
	t.Parallel()
	agent := startAgent(t,
		withSetting("from_a_newer_version", map[string]any{"enabled": true}),
		withSetting("log", map[string]any{"level": "warn", "max_file_mb": 1, "max_files": 2}),
	)
	logDir := filepath.Join(agent.StateDir, "agent", "log")
	names := fileNames(t, logDir)
	if len(names) != 1 {
		t.Fatalf("log directory holds %v, want one file", names)
	}
	warned := map[string]bool{}
	for _, line := range readLogLines(t, filepath.Join(logDir, names[0])) {
		if line["level"] == "INFO" {
			t.Errorf("log.level is warn, but the log holds an INFO line: %v", line)
		}
		if setting, ok := line["setting"].(string); ok && line["level"] == "WARN" {
			warned[setting] = true
		}
	}
	for _, setting := range []string{"from_a_newer_version", "log.max_file_mb", "log.max_files"} {
		if !warned[setting] {
			t.Errorf("no warning names the unknown setting %q", setting)
		}
	}
}

// checkFixedFields checks the three fields that every log line has.
func checkFixedFields(t *testing.T, line map[string]any) {
	t.Helper()
	stamp, _ := line["time"].(string)
	if _, err := time.Parse(time.RFC3339, stamp); err != nil || !strings.HasSuffix(stamp, "Z") {
		t.Errorf("time %q is not RFC 3339 in UTC, in line %v", stamp, line)
	}
	switch line["level"] {
	case "DEBUG", "INFO", "WARN", "ERROR":
	default:
		t.Errorf("level %q is not DEBUG, INFO, WARN or ERROR, in line %v", line["level"], line)
	}
	if msg, _ := line["msg"].(string); msg == "" {
		t.Errorf("msg is missing or empty in line %v", line)
	}
}

// readLogLines reads a log file and decodes every line as one JSON object.
func readLogLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var lines []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("log line %q is not a JSON object: %v", scanner.Text(), err)
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// fileNames returns the names in dir, sorted.
func fileNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

// A competing agent could expire a retained request before it even tries
// to bind the owner's port. A different port would let both accept work.
func TestExclusiveStateOwner(t *testing.T) {
	covers(t, "PROC-2", "OPS-6", "REL-4", "ADR 0027", "ADR 0049")
	t.Parallel()
	dir := t.TempDir()
	owner := startAgent(t, inConfigDir(dir), ageLimit(0))
	req := client.StartRequest{RequestID: "retained", Argv: steps("exit:0")}
	first := startProcess(t, owner, req)
	requireExited(t, waitFinished(t, owner, first.ID), 0)
	select {
	case <-time.After(1500 * time.Millisecond):
	case <-caseContext(t).Done():
		t.Fatal("case expired during age observation")
	}
	logs := filepath.Join(owner.StateDir, "agent", "log")
	before := fileNames(t, logs)
	for _, addr := range []string{owner.Listen.Address, "127.0.0.1:0"} {
		path, _ := writeConfig(t, inConfigDir(dir), ageLimit(1), withSetting("listen", addr))
		code, stderr := runToExit(t, "serve", "--dev", "--config", path)
		if code != 1 || !strings.Contains(stderr, "state location is already in use") {
			t.Errorf("listen %s: want ownership refusal with exit 1, got %d: %s", addr, code, stderr)
		}
		if got := fileNames(t, logs); !slices.Equal(got, before) {
			t.Errorf("logs changed from %v to %v", before, got)
		}
		if got, err := readListenFile(t, filepath.Join(owner.StateDir, "agent", "listen.json")); err != nil || got != owner.Listen {
			t.Errorf("discovery changed: %+v, %v", got, err)
		}
		requireRepeat(t, owner, req, first.ID)
	}
	hold := newGate(t)
	live := startProcess(t, owner, client.StartRequest{Argv: steps("await:"+hold.path, "exit:7")})
	if p := waitRunning(t, owner, live.ID); p.State != client.StateRunning {
		t.Fatalf("expected a live runner before killing the agent, got %s", p.State)
	}
	owner.Kill()
	replacement := startAgent(t, inConfigDir(dir), ageLimit(0))
	requireRepeat(t, replacement, req, first.ID)
	hold.open()
	requireExited(t, waitFinished(t, replacement, live.ID), 7)
}

// A directory at the lock path makes opening the lock fail even for a
// privileged agent. Startup must fail closed for errors besides contention.
func TestUnusableStateLock(t *testing.T) {
	covers(t, "ADR 0049")
	t.Parallel()
	path, root := writeConfig(t)
	dir := filepath.Join(root, "agent")
	if err := os.MkdirAll(filepath.Join(dir, "agent.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, stderr := runToExit(t, "serve", "--dev", "--config", path)
	if code != 1 || !strings.Contains(stderr, "agent.lock") {
		t.Errorf("want lock failure with exit 1, got %d: %s", code, stderr)
	}
	if got := fileNames(t, root); !slices.Equal(got, []string{"agent"}) {
		t.Errorf("state after refusal: %v", got)
	}
	if got := fileNames(t, dir); !slices.Equal(got, []string{"agent.lock"}) {
		t.Errorf("agent directory after refusal: %v", got)
	}
}
