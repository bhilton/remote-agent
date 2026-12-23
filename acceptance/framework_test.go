package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

const frameworkDumpRepeats = 1024

// TestFrameworkWorkflow exercises a controller that must keep evidence even
// when the command reports a failed test.
func TestFrameworkWorkflow(t *testing.T) {
	covers(t, "FILE-1", "FILE-2", "FILE-3", "FILE-4", "FILE-5", "LOG-2", "LOG-3", "LOG-4", "PROC-2", "OPS-7", "OPS-8", "ADR 0051")
	t.Parallel()
	bothModes(t, frameworkWorkflow)
}

// These harnesses build the pinned development binary. Check before
// staging a fresh job, leaving recovery of previous work independent.
func readyForWork(info *client.AgentInfo, containment string) bool {
	return info.Version == "0.0.0-dev" && info.RequestIndexComplete &&
		info.ProcessContainment == containment && info.ProcessContainmentAvailable && info.ProcessCleanupReady
}

func frameworkWorkflow(t *testing.T, mode agentMode) {
	agent := mode.start(t)
	ctx := caseContext(t)
	info, err := agent.Client.Agent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH || info.StateDir == "" {
		t.Fatalf("unexpected target %s/%s with state %q", info.OS, info.Arch, info.StateDir)
	}
	// These portable cases deliberately accept process groups on Linux.
	want := client.ContainmentProcessGroup
	if runtime.GOOS == "windows" {
		want = client.ContainmentJobObject
	}
	if !readyForWork(info, want) {
		t.Fatalf("agent not ready for this job: %+v", info)
	}
	assigned := t.TempDir()
	evidence := t.TempDir()
	for _, dir := range []string{assigned, info.StateDir} {
		space, err := agent.Client.FilesystemSpace(ctx, dir)
		if err != nil || space.AvailableBytes == 0 {
			t.Fatalf("space for %s: %+v (%v)", dir, space, err)
		}
	}

	workspace := filepath.Join(assigned, "run")
	_, created, err := agent.Client.MakeDirectoryWithOptions(ctx, workspace, client.MakeDirectoryOptions{Exclusive: true})
	if err != nil || !created {
		t.Fatalf("exclusive workspace created %t: %v", created, err)
	}
	seed := strings.Repeat("0123456789abcd\x00\xff", 256)
	written, created := upload(t, agent, filepath.Join(workspace, "input", "seed.bin"), seed, client.WriteFileOptions{CreateParents: true})
	if !created || written.SHA256 != sumOf(seed) {
		t.Fatal("nested fixture was not staged intact")
	}

	// The same readiness word appears in both runs. Only the suffix after
	// the checkpoint can release this command.
	const stale = "previous ready\n"
	const fresh = "current ready\n"
	log := filepath.Join(assigned, "app.log")
	upload(t, agent, log, stale, client.WriteFileOptions{})
	paths := []string{filepath.Join(assigned, "*.log")}
	found := fmt.Sprintf("found 1 app.log %d", len(stale))
	cursor := endCursor(t, agent, paths, found)
	// An unexpected checkpoint event can be a file error. Never launch on it.
	if t.Failed() {
		return
	}
	gate := newGate(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		RequestID:          "framework-run", Cwd: workspace,
		Argv: steps("hold:"+log, "put:"+fresh, "release:", "await:"+gate.path,
			"hold:result.log", "put:failed", "hold:debug.log", "put:extra", "hold:other.LOG", "put:wrong case",
			"hold:summary.txt", "put:one failure", "hold:dump.bin", fmt.Sprintf("repeat:%d:input/seed.bin", frameworkDumpRepeats), "release:", "exit:7"),
	})
	live := follow(t, agent, client.FollowOptions{Paths: paths, Cursor: cursor})
	live.untilData(1, fresh)
	live.requireEvents(found)
	live.close()
	if t.Failed() {
		return
	}
	upload(t, agent, gate.path, "continue", client.WriteFileOptions{})
	finished := waitFinished(t, agent, started.ID)
	if finished.ExitCode != nil && *finished.ExitCode != 7 {
		t.Logf("helper stderr: %s", readOutput(t, agent, started.ID, client.Stderr, client.OutputOptions{}))
	}
	requireExited(t, finished, 7)
	outcome, err := json.Marshal(finished)
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(evidence, "outcome.json")
	writeLocal(t, record, string(outcome))

	collectFrameworkArchive(t, agent, workspace, evidence)
	resumeFrameworkDump(t, agent, filepath.Join(workspace, "dump.bin"), evidence, seed)
	saved, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var result client.Process
	if err := json.Unmarshal(saved, &result); err != nil {
		t.Fatal(err)
	}
	if result.ID != started.ID {
		t.Fatalf("saved process %q, want %q", result.ID, started.ID)
	}
	requireExited(t, &result, 7)
	if t.Failed() {
		return
	}
	if err := agent.Client.RemoveFile(ctx, workspace, true); err != nil {
		t.Fatal(err)
	}
	_, err = agent.Client.StatFile(ctx, workspace)
	requireErrorCode(t, err, http.StatusNotFound, "file_not_found")
	if got := download(t, agent, log, 0); got != stale+fresh {
		t.Fatalf("retained log = %q", got)
	}
}

func collectFrameworkArchive(t *testing.T, agent *Agent, workspace, evidence string) {
	t.Helper()
	body, err := agent.Client.ArchiveDirectoryWithOptions(caseContext(t), workspace, client.ArchiveDirectoryOptions{
		Include: []string{"**/*.log", "summary.txt"}, Exclude: []string{"debug.log"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	archive, err := os.Create(filepath.Join(evidence, "results.tar"))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	got := archiveMembers(t, io.TeeReader(body, archive))
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"result.log": "failed", "summary.txt": "one failure"}
	if !maps.Equal(got, want) {
		t.Fatalf("archive members %v, want %v", got, want)
	}
}

func resumeFrameworkDump(t *testing.T, agent *Agent, path, evidence, seed string) {
	t.Helper()
	saved, err := os.Create(filepath.Join(evidence, "dump.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	ctx := caseContext(t)
	first, err := agent.Client.ReadFile(ctx, path, client.ReadFileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Interrupt mid-block, then resume from exactly the bytes retained.
	retained, err := io.CopyN(saved, first, 65537)
	first.Close()
	if err != nil {
		t.Fatal(err)
	}
	wantSize := int64(frameworkDumpRepeats * len(seed))
	if retained <= 0 || retained >= wantSize {
		t.Fatalf("wanted a partial download, retained %d of %d bytes", retained, wantSize)
	}
	rest, err := agent.Client.ReadFile(ctx, path, client.ReadFileOptions{Offset: retained})
	if err != nil {
		t.Fatal(err)
	}
	defer rest.Close()
	if _, err := io.Copy(saved, rest); err != nil {
		t.Fatal(err)
	}
	if _, err := saved.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	n, err := io.Copy(digest, saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := saved.Close(); err != nil {
		t.Fatal(err)
	}
	wantDigest := sha256.New()
	block := []byte(seed)
	for range frameworkDumpRepeats {
		wantDigest.Write(block)
	}
	if n != wantSize || !bytes.Equal(digest.Sum(nil), wantDigest.Sum(nil)) {
		t.Fatalf("resumed dump has %d bytes and digest %x", n, digest.Sum(nil))
	}
}
