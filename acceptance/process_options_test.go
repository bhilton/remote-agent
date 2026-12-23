package acceptance

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

func TestInlineOutputAndResume(t *testing.T) {
	covers(t, "PROC-12", "PROC-3", "ADR 0043")
	t.Parallel()
	bothModes(t, inlineOutputAndResume)
}

func inlineOutputAndResume(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	argv := steps()
	for range 256 {
		argv = append(argv, "bytes:")
	}
	want := make([]byte, 64<<10)
	for i := range want {
		want[i] = byte(i)
	}
	for _, suffix := range []string{"", "!"} {
		req := client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: append(argv, "out:"+suffix)}
		p, _, err := agent.Client.StartProcess(t.Context(), req, client.ProcessOptions{Wait: true, IncludeOutput: true})
		if err != nil {
			t.Fatal(err)
		}
		requireExited(t, p, 0)
		out := p.Stdout
		if out == nil || out.Size != int64(len(want)+len(suffix)) || !bytes.Equal(out.Data, want) || out.More != (suffix != "") {
			t.Fatalf("wrong prefix, size or more flag for %d bytes", len(want)+len(suffix))
		}
		if got := readOutput(t, agent, p.ID, client.Stdout, client.OutputOptions{Offset: int64(len(out.Data))}); got != suffix {
			t.Errorf("resumed with %q, want %q", got, suffix)
		}
		if p.Stderr == nil || p.Stderr.Data == nil || len(p.Stderr.Data) != 0 || p.Stderr.More {
			t.Errorf("empty stderr: %+v", p.Stderr)
		}
	}
}

func TestStartWaitExpiresThenLookupIncludesOutput(t *testing.T) {
	covers(t, "PROC-12", "PROC-9", "ADR 0043")
	t.Parallel()
	agent := startAgent(t)
	gate := newGate(t)
	mark := filepath.Join(t.TempDir(), "ready")
	req := client.StartRequest{ExpectedInstanceID: agent.InstanceID, Argv: steps("out:first", "mark:"+mark, "await:"+gate.path, "err:last"), Capture: &client.Capture{Stderr: client.CaptureStdout}}
	before := time.Now()
	p, _, err := agent.Client.StartProcess(t.Context(), req, client.ProcessOptions{Wait: true, WaitTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if p.State == client.StateFinished || time.Since(before) < 900*time.Millisecond || p.Stdout == nil || p.Stdout.Data != nil {
		t.Fatalf("unexpected timeout response: %+v", p)
	}
	awaitFile(t, mark)
	waitRunning(t, agent, p.ID)
	running, err := agent.Client.Process(t.Context(), p.ID, client.ProcessOptions{IncludeOutput: true})
	if err != nil {
		t.Fatal(err)
	}
	if running.State != client.StateRunning || running.Stdout == nil || string(running.Stdout.Data) != "first" || running.Stderr != nil {
		t.Fatalf("running snapshot: %+v", running)
	}
	gate.open()
	finished, err := agent.Client.Process(t.Context(), p.ID, client.ProcessOptions{Wait: true, IncludeOutput: true})
	if err != nil {
		t.Fatal(err)
	}
	requireExited(t, finished, 0)
	if finished.Stdout == nil || string(finished.Stdout.Data) != "firstlast" || finished.Stderr != nil {
		t.Fatalf("merged output: %+v", finished)
	}
}

func TestRepeatCanWaitAndIncludeOutput(t *testing.T) {
	covers(t, "PROC-12", "PROC-2", "ADR 0043")
	t.Parallel()
	agent := startAgent(t)
	gate := newGate(t)
	mark := filepath.Join(t.TempDir(), "ready")
	req := client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		RequestID:          "repeat",
		Argv:               steps("out:discard", "err:kept", "mark:"+mark, "await:"+gate.path),
		Capture:            &client.Capture{Stdout: client.CaptureDiscard},
	}
	started := startProcess(t, agent, req)
	awaitFile(t, mark)
	waitRunning(t, agent, started.ID)

	before := time.Now()
	p, created, err := agent.Client.StartProcess(t.Context(), req, client.ProcessOptions{Wait: true, WaitTimeout: time.Second, IncludeOutput: true})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(before); elapsed < 900*time.Millisecond || elapsed > 10*time.Second || p.State != client.StateRunning {
		t.Errorf("repeat answered after %s with state %q, want the running process after one second", elapsed, p.State)
	}
	if created || p.ID != started.ID || p.Stdout != nil || p.Stderr == nil || string(p.Stderr.Data) != "kept" {
		t.Errorf("unexpected repeat: created %v, process %+v", created, p)
	}
	gate.open()
	requireExited(t, waitFinished(t, agent, started.ID), 0)
}
