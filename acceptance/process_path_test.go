package acceptance

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

// Give just this agent a second name for testprog, leaving the original
// name outside its search path and the system shell available for scripts.
func startLookupAgent(t *testing.T) (*Agent, []string) {
	t.Helper()
	dir := t.TempDir()
	alias := filepath.Join(dir, "lookup-program"+filepath.Ext(helperBinary))
	// Windows can refuse to remove a hard link while another parallel
	// case is running testprog.exe, blocking temporary directory cleanup.
	if runtime.GOOS == "windows" || os.Link(helperBinary, alias) != nil {
		data, err := os.ReadFile(helperBinary)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(alias, data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" && sameFile(t, alias, helperBinary) {
		t.Fatal("the Windows lookup program must be a separate copy of testprog")
	}
	// The caller may have put the bundle itself on PATH. Unix runners
	// look up bash by name, while Windows uses an absolute shell path.
	path := dir
	if runtime.GOOS != "windows" {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Fatal(err)
		}
		path += string(os.PathListSeparator) + filepath.Dir(bash)
	}
	return startBinary(t, agentBinary, nil, append(os.Environ(), "PATH="+path)), helperSteps("lookup-program", *helperLimit, "exit:13")
}

// helperByName returns the helper program's directory, which is not in the
// agent's PATH, and its name without that directory and without the
// extension Windows gives it.
func helperByName() (dir, name string) {
	dir, name = filepath.Split(helperBinary)
	return filepath.Clean(dir), strings.TrimSuffix(name, ".exe")
}

// stepsByName is steps with the helper program named without its directory.
func stepsByName(list ...string) []string {
	_, name := helperByName()
	return helperSteps(name, *helperLimit, list...)
}

// lookupVariablesOnWindowsOnly are names that Windows takes for variables
// its program lookup reads, and that other systems take for variables like
// any other: Windows compares names without regard to case, and only its
// lookup reads PATHEXT.
var lookupVariablesOnWindowsOnly = []string{"Path", "PATHEXT"}

// The agent looks a program that is named without a directory up in its own
// PATH. A request that names its program that way and also sets PATH in env
// is refused, because its sender expects the PATH of the request to decide
// what runs. Nothing is recorded: no process exists afterwards, and the
// request_id of a refused request is still free.
func TestProgramWithoutDirectoryIsRefusedWhenEnvSetsPath(t *testing.T) {
	covers(t, "PROC-1", "ADR 0027")
	t.Parallel()
	agent, inPath := startLookupAgent(t)
	helperDir, _ := helperByName()
	byName := stepsByName("exit:7")

	refused := map[string]client.StartRequest{
		// The helper program is only in the PATH of the request.
		"a program in the PATH of the request": {ExpectedInstanceID: agent.InstanceID, Argv: byName, Env: map[string]string{"PATH": helperDir}},
		"a program in the PATH of the agent":   {ExpectedInstanceID: agent.InstanceID, Argv: inPath, Env: map[string]string{"PATH": t.TempDir()}},
		"an empty PATH":                        {ExpectedInstanceID: agent.InstanceID, Argv: byName, Env: map[string]string{"PATH": ""}},
	}
	if runtime.GOOS == "windows" {
		for _, variable := range lookupVariablesOnWindowsOnly {
			refused["the variable spelled "+variable] = client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: byName, Env: map[string]string{variable: helperDir}}
		}
	}
	for name, request := range refused {
		t.Run(name, func(t *testing.T) {
			requireLookupRefused(t, agent, request)
		})
	}

	// A repeat of a refused request is refused the same way, also with a
	// request_id.
	repeated := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "refused-twice", Argv: byName, Env: map[string]string{"PATH": helperDir}}
	requireLookupRefused(t, agent, repeated)
	requireLookupRefused(t, agent, repeated)

	if all, err := agent.Client.Processes(context.Background(), client.ProcessFilter{}); err != nil || len(all) != 0 {
		t.Errorf("the agent lists %d processes (%v) after refusing every request, want none", len(all), err)
	}

	// The refused request was not recorded, so its request_id starts a
	// process when the request is put right.
	repeated.Argv = steps("exit:7")
	requireExited(t, waitFinished(t, agent, startProcess(t, agent, repeated).ID), 7)
}

// requireLookupRefused fails the case unless the agent refuses the request
// as invalid and says what the client can do instead.
func requireLookupRefused(t *testing.T, agent *Agent, request client.StartRequest) {
	t.Helper()
	_, _, err := agent.Client.StartProcess(context.Background(), request, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusBadRequest, "invalid_request")
	for _, advice := range []string{"full path", "script"} {
		if !strings.Contains(err.Error(), advice) {
			t.Errorf("the refusal says %q, want it to name %q as a way out", err, advice)
		}
	}
}

// The refusal is narrow. Everything else about finding a program is as it
// is without it: a name without a directory is looked up in the agent's
// PATH, a program named with its directory runs whatever env sets, and a
// script finds its programs in the PATH of the request, because the shell
// looks them up in the environment of the command.
func TestProgramLookupOutsideTheRefusal(t *testing.T) {
	covers(t, "PROC-1", "PROC-2", "PROC-10", "ADR 0027")
	t.Parallel()
	agent, inPath := startLookupAgent(t)
	helperDir, _ := helperByName()
	elsewhere := t.TempDir()

	t.Run("a name in the agent's PATH, with other variables", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: inPath, Env: map[string]string{"OTHER": "value"}})
		requireExited(t, waitFinished(t, agent, started.ID), 13)
	})
	t.Run("a name that is not in the agent's PATH", func(t *testing.T) {
		started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: stepsByName("exit:7")})
		finished := waitFinished(t, agent, started.ID)
		if finished.Outcome != client.OutcomeStartFailed || finished.Detail == "" {
			t.Errorf("outcome %q with detail %q, want start_failed and a reason", finished.Outcome, finished.Detail)
		}
	})
	t.Run("a full path, with PATH and PATHEXT set", func(t *testing.T) {
		env := map[string]string{"PATH": elsewhere, "PATHEXT": ".COM"}
		started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("exit:7"), Env: env})
		requireExited(t, waitFinished(t, agent, started.ID), 7)
	})
	t.Run("a script finds its program in the PATH of the request", func(t *testing.T) {
		command := strings.Join(stepsByName("exit:7"), " ")
		shell := script(
			command+"\n",
			"@echo off\n"+command+"\nexit /b %errorlevel%\n",
		)
		started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Script: shell.text, Env: map[string]string{"PATH": helperDir}})
		requireExited(t, waitFinished(t, agent, started.ID), 7)
	})
	// Unix compares variable names exactly and its lookup reads PATH alone:
	// these are other variables there, and the request is accepted.
	if runtime.GOOS != "windows" {
		t.Run("a name in the agent's PATH, with variables only Windows reads", func(t *testing.T) {
			env := map[string]string{}
			for _, variable := range lookupVariablesOnWindowsOnly {
				env[variable] = elsewhere
			}
			started := startProcess(t, agent, client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: inPath, Env: env})
			requireExited(t, waitFinished(t, agent, started.ID), 13)
		})
	}
}
