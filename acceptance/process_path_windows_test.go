package acceptance

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// A relative application name passed straight to CreateProcess can run a
// different copy from the runner's directory with the expected cwd and exit
// code. Check the loaded image independently of the command line.
func TestWindowsExecutableLookup(t *testing.T) {
	covers(t, "PROC-1", "PROC-2", "PROC-3", "ADR 0017", "ADR 0027")
	t.Parallel()

	inherited := t.TempDir()
	// Go rejects relative executables when an explicit working directory
	// starts with a UNC or extended path prefix.
	drive := filepath.VolumeName(inherited)
	if len(drive) != 2 {
		t.Skip("requires a temporary directory on a drive letter")
	}
	requested := filepath.Join(inherited, "requested directory")
	if err := os.Mkdir(requested, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(helperBinary)
	if err != nil {
		t.Fatal(err)
	}
	copyProgram := func(dir, name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	other := copyProgram(inherited, "probe.exe")
	target := copyProgram(requested, "probe.exe")
	com := copyProgram(requested, "other.com")
	versioned := copyProgram(requested, "probe.v1.exe")
	// A missing explicit .exe must neither fall back to the runner's copy
	// nor acquire another extension through a second lookup.
	copyProgram(inherited, "missing.exe")
	copyProgram(requested, "missing.exe.exe")

	env := append(os.Environ(), "PATHEXT=.EXE;.COM", "PATH=.", "GODEBUG=execerrdot=1")
	agent := startBinaryIn(t, inherited, agentBinary, nil, env)
	check := func(t *testing.T, cwd, program, want string) {
		t.Helper()
		started := startProcess(t, agent, client.StartRequest{
			ExpectedInstanceID: agent.InstanceID,
			Cwd:                cwd,
			Argv:               []string{program, "dump"},
		})
		p := waitFinished(t, agent, started.ID)
		if want == "" {
			if p.Outcome != client.OutcomeStartFailed || p.Detail == "" || p.PID != 0 || p.StartedAt != nil || p.ExitCode != nil {
				t.Fatalf("%q: outcome=%q detail=%q pid=%d started=%v exit=%v", program, p.Outcome, p.Detail, p.PID, p.StartedAt, p.ExitCode)
			}
			return
		}
		requireExited(t, p, 0)
		var report struct{ Executable, Argv0, Cwd string }
		stdout := readOutput(t, agent, p.ID, client.Stdout, client.OutputOptions{})
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("the program printed %q: %v", stdout, err)
		}
		if !sameFile(t, report.Executable, want) {
			t.Errorf("loaded %q, want %q", report.Executable, want)
		}
		if report.Argv0 != program {
			t.Errorf("argv[0] = %q, want %q", report.Argv0, program)
		}
		if dir := cmp.Or(cwd, inherited); !sameFile(t, report.Cwd, dir) {
			t.Errorf("cwd = %q, want %q", report.Cwd, dir)
		}
	}
	for _, tc := range []struct{ name, cwd, program, want string }{
		{"absolute", requested, target, target},
		{"relative", requested, `.\probe.exe`, target},
		{"extensionless", requested, `.\probe`, target},
		{"dotted base", requested, `.\probe.v1`, versioned},
		{"implicit current directory", requested, "probe.exe", ""},
		{"alternate extension", requested, `.\other`, com},
		{"inherited", "", `.\probe.exe`, other},
		{"drive relative", requested, drive + "probe.exe", target},
		{"rooted", requested, target[len(drive):], target},
		{"missing", requested, `.\missing.exe`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) { check(t, tc.cwd, tc.program, tc.want) })
	}
}
