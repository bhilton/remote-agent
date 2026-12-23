//go:build !acceptance_bundle

package acceptance

import (
	"debug/buildinfo"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

var (
	fixtureAgent = flag.String("fixture-agent", "", "absolute path to a trusted process fixture producer")
	fixtureDir   = flag.String("fixture-dir", "", "new process fixture directory")
)

// Only the explicit generation command may write a new historical set.
// Keep the calls to the producer separate from the reader under test.
func TestGenerateProcessFixtures(t *testing.T) {
	covers(t, "ADR 0021")
	if *fixtureAgent == "" && *fixtureDir == "" {
		t.Skip("see testdata/processes/README.md to generate fixtures")
	}
	if !filepath.IsAbs(*fixtureAgent) || *fixtureDir == "" {
		t.Fatal("supply an absolute -fixture-agent and a new -fixture-dir")
	}
	set := fixtureProducer(t, *fixtureAgent)
	if err := os.Mkdir(*fixtureDir, 0700); err != nil {
		t.Fatal(err)
	}

	config := t.TempDir()
	path, _ := helperByName()
	if runtime.GOOS != "windows" {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Fatal(err)
		}
		path += string(os.PathListSeparator) + filepath.Dir(bash)
	}
	launch := func(boot string) *Agent {
		return startBinary(t, *fixtureAgent, nil, []string{"PATH=" + path}, inConfigDir(config), simulatedBoot(boot))
	}
	a := launch("fixture-before")
	info, err := a.Client.Agent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	set.Version = info.Version
	set.Cases = fixtureRequests()
	root := filepath.Join(a.StateDir, "processes")
	var interrupted string
	for i := range set.Cases {
		c := &set.Cases[i]
		c.Request.ExpectedInstanceID = a.InstanceID
		c.ID = startProcess(t, a, c.Request).ID
		switch c.Name {
		case "stopped":
			waitRunning(t, a, c.ID)
			stopProcess(t, a, c.ID)
		case "interrupted":
			interrupted = c.ID
		}
		waitFinished(t, a, c.ID)
	}
	a.Stop()

	// Simulate loss of the last journal entry only in disposable state.
	// Let the producer itself write the verdict on the next boot.
	omitJournalEvent(t, root, interrupted, "finished")
	a = launch("fixture-after")
	for i := range set.Cases {
		recordFixtureResult(t, a, &set.Cases[i])
	}
	for _, c := range set.Cases {
		copyFixtureRecords(t, root, c.ID)
	}
	data, err := json.MarshalIndent(set, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeLocal(t, filepath.Join(*fixtureDir, "manifest.json"), string(data)+"\n")
}

func recordFixtureResult(t *testing.T, a *Agent, c *retainedProcess) {
	p := waitFinished(t, a, c.ID)
	switch c.Name {
	case "interrupted":
		requireInterrupted(t, p, client.InterruptReboot)
	case "failed":
		if p.Outcome != client.OutcomeStartFailed {
			t.Fatalf("expected failed start, got %+v", p)
		}
	case "stopped":
		requireStopped(t, p, client.OutcomeStopped, client.StopReasonClient, true)
	case "argv":
		requireExited(t, p, 7)
	default:
		requireExited(t, p, 0)
	}
	c.Capture, c.GraceSeconds, c.LeftoverChildren = p.Capture, p.GraceSeconds, p.LeftoverChildren
	c.Outcome, c.FinishedAt, c.ExitCode = p.Outcome, *p.FinishedAt, p.ExitCode
	c.Stop, c.InterruptReason = p.Stop, p.InterruptReason
	if p.Capture.Stdout == client.CaptureFile {
		c.Stdout = readOutput(t, a, c.ID, client.Stdout, client.OutputOptions{})
	}
	if p.Capture.Stderr == client.CaptureFile {
		c.Stderr = readOutput(t, a, c.ID, client.Stderr, client.OutputOptions{})
	}
	if c.Name == "script" && (strings.TrimSpace(c.Stdout) != "fixture" || c.Stderr != "") {
		t.Fatal("fixture script output includes unexpected text")
	}
}

// Exercise the producer script on each CI platform even when generation is off.
func TestFixtureScriptOutput(t *testing.T) {
	covers(t, "PROC-10", "ADR 0021")
	t.Parallel()
	a := startAgent(t)
	c := fixtureScript()
	c.Request.ExpectedInstanceID = a.InstanceID
	c.ID = startProcess(t, a, c.Request).ID
	recordFixtureResult(t, a, &c)
}

func fixtureScript() retainedProcess {
	// Suppress the cmd.exe prompt because it can expose the checkout path.
	return retainedProcess{Name: "script", Request: client.StartRequest{RequestID: "fixture-script", Script: script("echo fixture", "@echo fixture").text}}
}

func fixtureProducer(t *testing.T, path string) processFixture {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if info.Path != agentPackage || settings["vcs"] != "git" || settings["vcs.modified"] != "false" ||
		settings["vcs.revision"] == "" || settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		t.Fatal("expected a native agent built from a clean Git revision with VCS stamping")
	}
	return processFixture{Revision: settings["vcs.revision"], Platform: runtime.GOOS + "/" + runtime.GOARCH}
}

func fixtureRequests() []retainedProcess {
	return []retainedProcess{
		{Name: "argv", Request: client.StartRequest{RequestID: "fixture-argv", Argv: stepsByName("out:answer", "err:diagnostic", "exit:7")}},
		fixtureScript(),
		{Name: "options", Request: client.StartRequest{
			RequestID: "fixture-options", Argv: []string{"testprog", "steps", "err:merged", "exit:0"},
			Env: map[string]string{"FIXTURE": "a&b", "EMPTY": ""}, Labels: map[string]string{"task": "sample", "group": "one"},
			TimeoutSeconds: 60, GraceSeconds: client.Seconds(3), LeftoverChildren: client.LeftoverKeep,
			Capture: &client.Capture{Stdout: client.CaptureFile, Stderr: client.CaptureStdout},
		}},
		{Name: "failed", Request: client.StartRequest{RequestID: "fixture-failed", Argv: []string{"fixture-missing-program"}}},
		{Name: "stopped", Request: client.StartRequest{RequestID: "fixture-stopped", Argv: stepsByName("await:fixture-absent"), GraceSeconds: client.Seconds(0)}},
		{Name: "interrupted", Request: client.StartRequest{RequestID: "fixture-interrupted", Argv: stepsByName("out:before", "exit:0")}},
		{Name: "anonymous", Request: client.StartRequest{Argv: stepsByName("exit:0")}},
	}
}

func copyFixtureRecords(t *testing.T, root, id string) {
	// Exclude locks and diagnostic logs, which can contain host paths.
	for _, name := range []string{"request.json", "runner.ndjson", "control/stop.json", "verdict.json", "stdout.log", "stderr.log", "script.sh", "script.bat"} {
		data, err := os.ReadFile(filepath.Join(root, id, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(*fixtureDir, "processes", id, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		writeLocal(t, dst, string(data))
	}
}
