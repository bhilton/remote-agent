//go:build !acceptance_bundle

package acceptance

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

// TestPythonOperationCoverage checks declared coverage in python/tests/consumer.py.
// TestPythonClient exercises the behavior against the installed wheel.
func TestPythonOperationCoverage(t *testing.T) {
	covers(t, "QA-1", "ADR 0054")
	coverage := map[string]struct{ calls, scenarios string }{
		"getAgent":         {"inspect", "inspect"},
		"startProcess":     {"processes.start", "_commands"},
		"listProcesses":    {"processes.list", "_manage"},
		"getProcess":       {"processes.get, processes.wait", "_commands"},
		"deleteProcess":    {"processes.remove", "_manage"},
		"stopProcess":      {"processes.stop", "_manage"},
		"getProcessStdout": {"processes.stdout, processes.follow_stdout", "_output, _live_output"},
		"getProcessStderr": {"processes.stderr, processes.follow_stderr", "_commands, _live_output"},
		"readFile":         {"files.read", "_read_file"},
		"writeFile":        {"files.write", "_write_file"},
		"statFile":         {"files.stat", "_files"},
		"filesystemSpace":  {"files.space", "_files"},
		"listFiles":        {"files.list", "_directories"},
		"checksumFile":     {"files.checksum", "_files"},
		"archiveFiles":     {"files.archive", "_archive"},
		"makeDirectory":    {"files.mkdir", "_directories"},
		"deleteFile":       {"files.remove", "_directories"},
		"followFiles":      {"logs.baseline, logs.collect, logs.follow", "_logs, _live_logs"},
	}

	doc, err := openapi3.NewLoader().LoadFromFile(filepath.Join(contractRoot, "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]string)
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			route := method + " " + path
			id := op.OperationID
			if strings.TrimSpace(id) == "" {
				t.Errorf("%s has no operationId", route)
				continue
			}
			if first, ok := seen[id]; ok {
				t.Errorf("%s and %s share operationId %q", first, route, id)
			}
			seen[id] = route
			entry := coverage[id]
			if strings.TrimSpace(entry.calls) == "" || strings.TrimSpace(entry.scenarios) == "" {
				t.Errorf("%s (%s) needs a Python client call and consumer scenario", route, id)
			}
		}
	}
	for id := range coverage {
		if _, ok := seen[id]; !ok {
			t.Errorf("Python coverage names unknown operationId %q", id)
		}
	}
}

// TestPythonClient exercises one installed wheel directly and through both examples.
func TestPythonClient(t *testing.T) {
	covers(t, "CONN-4", "SEC-5", "OPS-8", "QA-1", "OPS-2", "ADR 0054")
	if !candidate.enabled && os.Getenv("PYTHON_CLIENT_INTEGRATION") != "1" {
		t.Skip("run with the installed Python client exercise")
	}
	python, consumer := installPythonClient(t)
	t.Run("consumer", func(t *testing.T) { pythonConsumer(t, python, consumer) })
	t.Run("controller", func(t *testing.T) { pythonController(t, python) })
	t.Run("workload", func(t *testing.T) {
		covers(t, "QA-1", "SEC-5", "PROC-2", "FILE-1", "FILE-5", "LOG-2", "LOG-3", "LOG-4", "CONN-4", "ADR 0055", "ADR 0056")
		s := provision(t)
		a := startWithCredentials(t, s.config(t), append(s.settings(), portableContainment)...)
		binary := filepath.Join(t.TempDir(), "native executor.exe")
		if err := build(binary, "../examples/workload/executor"); err != nil {
			t.Fatal(err)
		}
		// The helper must abandon a late grant within the simulated 15s outage budget.
		wait := min(helperLimit.or(10*time.Second), 10*time.Second)
		gate := helperSteps(helperBinary, allowance(wait))
		scratch := t.TempDir()
		relay := workloadRelay(t, a.Listen.Address, filepath.Join(scratch, "handoff"))
		args := append([]string{"-E", "-s", "installed.py", a.BaseURL, s.dir, binary, scratch, relay}, gate...)
		runPythonCommand(t, "../examples/workload", python, args...)
		t.Run("failures", func(t *testing.T) {
			covers(t, "QA-1", "PROC-2", "PROC-5", "PROC-6", "ADR 0055")
			args := append([]string{"-E", "-s", "installed_failures.py", a.BaseURL, s.dir, binary, t.TempDir()}, steps()...)
			runPythonCommand(t, "../examples/workload", python, args...)
		})
	})
	t.Run("workload-restart", func(t *testing.T) {
		covers(t, "QA-1", "LOG-3", "REL-4", "PROC-2", "ADR 0055")
		runWorkloadRestart(t, python)
	})
}

// Compare every observation available on this platform with the Go client's.
func pythonConsumer(t *testing.T, python, consumer string) {
	dir := filepath.Dir(consumer)
	s := provision(t)
	cfg := s.config(t)
	settings := append(s.settings(), portableContainment)
	a := startWithCredentials(t, cfg, settings...)
	inspect := func(target *Agent) {
		t.Helper()
		info, err := target.Client.Agent(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		got := runPythonCommand(t, dir, python, "-I", consumer, target.BaseURL, s.dir, "inspect")
		var expected, actual map[string]any
		if json.Unmarshal(want, &expected) != nil || json.Unmarshal(got, &actual) != nil || !reflect.DeepEqual(actual, expected) {
			t.Fatalf("inspection %s, want %s", got, want)
		}
	}
	inspect(a)
	t.Run("files", func(t *testing.T) {
		covers(t, "FILE-1", "FILE-2", "FILE-3", "FILE-4", "FILE-5", "OPS-8", "LOG-2", "LOG-3", "LOG-4", "ADR 0054")
		runPythonCommand(t, dir, python, "-I", consumer, a.BaseURL, s.dir, "files")
	})
	var saved []byte
	t.Run("commands", func(t *testing.T) {
		covers(t, "FILE-1", "FILE-2", "FILE-3", "FILE-4", "FILE-5", "PROC-1", "PROC-2", "PROC-3",
			"PROC-4", "LOG-1", "LOG-2", "LOG-3", "LOG-4", "ADR 0046", "PROC-5", "PROC-6", "PROC-9", "PROC-10", "PROC-12",
			"OPS-6", "CONN-4", "ADR 0028", "ADR 0030", "ADR 0039", "ADR 0053", "ADR 0054")
		relay, cut := interruptedLogConnection(t, a.Listen.Address)
		args := append([]string{"-I", consumer, a.BaseURL, s.dir, "commands", relay}, steps()...)
		saved = runPythonCommand(t, dir, python, args...)
		select {
		case err := <-cut:
			if err != nil {
				t.Fatalf("log relay stopped before cutoff: %v", err)
			}
		default:
			t.Fatal("consumer did not exercise the log relay")
		}
		if len(saved) == 0 {
			t.Fatal("missing retained command identity")
		}
	})
	t.Run("workers", func(t *testing.T) {
		covers(t, "CONN-4", "PROC-2", "PROC-5", "LOG-1", "ADR 0054")
		args := append([]string{"-I", consumer, a.BaseURL, s.dir, "workers"}, steps()...)
		runPythonCommand(t, dir, python, args...)
	})
	runPythonCommand(t, dir, python, "-I", consumer, a.BaseURL, s.dir, "untrusted")
	a.Kill()
	runPythonCommand(t, dir, python, "-I", consumer, a.BaseURL, s.dir, "offline")
	b := startWithCredentials(t, cfg, append(settings, withSetting("listen", a.Listen.Address))...)
	if b.BaseURL != a.BaseURL || b.InstanceID == a.InstanceID {
		t.Fatalf("unexpected replacement from %s %s to %s %s", a.BaseURL, a.InstanceID, b.BaseURL, b.InstanceID)
	}
	inspect(b)
	if len(saved) != 0 {
		covers(t, "REL-4", "PROC-2", "PROC-3", "ADR 0054")
		runPythonCommand(t, dir, python, "-I", consumer, b.BaseURL, s.dir, "recover", string(saved))
	}
}

// Relay the first follow request through a real TCP peer. Closing it after
// 128 KiB cuts the 512 KiB append mid-group, well past the TLS handshake
// and initial checkpoint. Local socket shutdown behaves differently on Windows.
func interruptedLogConnection(t *testing.T, address string) (string, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	cut := make(chan error, 1)
	go func() {
		downstream, err := listener.Accept()
		if err != nil {
			cut <- err
			return
		}
		defer downstream.Close()
		upstream, err := net.DialTimeout("tcp", address, 5*time.Second)
		if err != nil {
			cut <- err
			return
		}
		defer upstream.Close()
		go io.Copy(upstream, downstream)
		_, err = io.CopyN(downstream, upstream, 128<<10)
		cut <- err
	}()
	return "https://" + listener.Addr().String(), cut
}

func buildPythonWheel(t *testing.T, dir string) string {
	t.Helper()
	runPythonCommand(t, "..", "uv", "build", "--package", "remote-agent-client", "--wheel", "--out-dir", dir)
	wheels, err := filepath.Glob(filepath.Join(dir, "*.whl"))
	if err != nil || len(wheels) != 1 {
		t.Fatalf("expected one wheel, got %v: %v", wheels, err)
	}
	return wheels[0]
}

func installPythonClient(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	wheel := candidate.wheel
	if !candidate.enabled {
		wheel = buildPythonWheel(t, dir)
	}
	constraints := filepath.Join(dir, "constraints.txt")
	runPythonCommand(t, "..", "uv", "export", "--locked", "--package", "remote-agent-client", "--no-dev", "--no-emit-workspace", "--no-hashes", "--output-file", constraints)
	runPythonCommand(t, "..", "uv", "venv", filepath.Join(dir, "env"))
	python := filepath.Join(dir, "env", "bin", "python")
	if runtime.GOOS == "windows" {
		python = filepath.Join(dir, "env", "Scripts", "python.exe")
	}
	install := []string{"pip", "install", "--python", python, "--constraints", constraints}
	if candidate.enabled {
		// Never reuse a cached install of another build with this pin.
		install = append(install, "--refresh-package", "remote-agent-client")
	}
	runPythonCommand(t, dir, "uv", append(install, wheel)...)
	// Keep both imports and type resolution outside the source tree.
	source, err := os.ReadFile("../python/tests/consumer.py")
	if err != nil {
		t.Fatal(err)
	}
	consumer := filepath.Join(dir, "consumer.py")
	if err := os.WriteFile(consumer, source, 0600); err != nil {
		t.Fatal(err)
	}
	if candidate.enabled {
		runPythonCommand(t, dir, python, "-I", consumer, "--check-version", candidate.version, wheel)
	} else {
		// A resolver override can substitute a different wheel with the same pin.
		other := filepath.Join(t.TempDir(), filepath.Base(wheel))
		data, err := os.ReadFile(wheel)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(other, data, 0600); err != nil {
			t.Fatal(err)
		}
		reject := func(pin, path, want string) {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), python, "-I", consumer, "--check-version", pin, path)
			if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
				t.Fatalf("expected %s: %v, output %s", want, err, out)
			}
		}
		pin := strings.Split(filepath.Base(wheel), "-")[1]
		reject(pin, other, "candidate wheel origin mismatch")
		reject("different", wheel, "candidate wheel mismatch")
		t.Setenv("RELEASE_EXPECTED_PYTHON", "0.0")
		reject(pin, wheel, "candidate Python mismatch")
	}
	t.Setenv("MYPYPATH", "")
	t.Setenv("PYTHONPATH", "")
	runPythonCommand(t, "..", "uv", "run", "--isolated", "--locked", "--package", "remote-agent-client", "--only-group", "dev", "mypy", "--strict", "--python-executable", python, "--cache-dir", filepath.Join(dir, "mypy"), consumer)
	return python, consumer
}

func runPythonCommand(t *testing.T, cwd, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = cwd
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}
