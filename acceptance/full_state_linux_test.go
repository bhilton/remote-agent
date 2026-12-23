//go:build linux

package acceptance

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/unix"
)

// TestFullStateVolume measures both sides of the last available page.
// The journal of an already running command has a page. A new one does not.
func TestFullStateVolume(t *testing.T) {
	covers(t, "OPS-8", "ADR 0050", "QA-1", "PROC-2", "PROC-3", "PROC-9", "ADR 0005", "ADR 0012", "ADR 0027", "ADR 0029")
	scratch := t.TempDir()
	dir, fsid := stateTmpfs(t, scratch)
	state := withSetting("state_dir", filepath.Join(dir, "state"))
	agent := startAgent(t, state)
	info, err := agent.Client.Agent(caseContext(t))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := agent.Client.FilesystemSpace(caseContext(t), info.StateDir)
	if err != nil || initial.TotalBytes != stateTmpfsSize || initial.AvailableBytes == 0 {
		t.Fatalf("initial state space = %+v, error %v", initial, err)
	}
	hold := newGate(t)
	marks := filepath.Join(scratch, "prior")
	prior := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "prior", Argv: steps("out:prefix", "mark:"+marks, "await:"+hold.path, "err:late", "exit:6")}
	first := startProcess(t, agent, prior)
	awaitFile(t, marks)
	if waitRunning(t, agent, first.ID).State != client.StateRunning {
		t.Fatal("command did not wait at gate")
	}
	filler := leaveOnePage(t, dir, fsid)
	lastMark := filepath.Join(scratch, "last")
	last := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "last", Argv: steps("mark:"+lastMark, "exit:7")}
	lost := startProcess(t, agent, last)
	awaitFile(t, lastMark)
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil || fs.Bavail != 0 {
		t.Fatalf("expected full filesystem, free blocks %d, error %v", fs.Bavail, err)
	}
	blockedMark := filepath.Join(scratch, "blocked")
	blocked := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "blocked", Argv: steps("mark:"+blockedMark, "exit:8")}
	ctx := caseContext(t)
	processes := filepath.Join(agent.StateDir, "processes")
	before := namesIn(t, processes)
	_, _, err = agent.Client.StartProcess(ctx, blocked, client.ProcessOptions{Wait: true})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	if !strings.Contains(err.Error(), "request.json") {
		t.Fatalf("missing request diagnostic: %v", err)
	}
	// A script needs space before the request itself. Neither failure may
	// leave a published directory that looks like a damaged acceptance.
	script := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "blocked-script", Script: "echo run >> \"$MARK\"", Env: map[string]string{"MARK": blockedMark}}
	_, _, err = agent.Client.StartProcess(ctx, script, client.ProcessOptions{Wait: true})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	if !strings.Contains(err.Error(), "script file") {
		t.Fatalf("missing script diagnostic: %v", err)
	}
	if after := namesIn(t, processes); !slices.Equal(before, after) {
		t.Fatalf("failed preparations changed process directories from %v to %v", before, after)
	}
	// A controller still needs to diagnose state exhaustion when it cannot
	// launch a command. The workspace lives on a different filesystem.
	full, err := agent.Client.FilesystemSpace(ctx, info.StateDir)
	if err != nil || full.TotalBytes != stateTmpfsSize || full.AvailableBytes != 0 {
		t.Fatalf("full state space = %+v, error %v", full, err)
	}
	checkFilesystemSpace(t, agent, scratch)
	// Following this link must cross from the workspace to the full volume.
	link := filepath.Join(scratch, "state-link")
	makeLink(t, info.StateDir, link)
	checkFilesystemSpace(t, agent, link)
	hold.open()
	requireExited(t, waitFinished(t, agent, first.ID), 6)
	if got := readOutput(t, agent, first.ID, client.Stderr, client.OutputOptions{}); got != "" {
		t.Fatalf("late stderr unexpectedly fit: %q", got)
	}
	// Wait through the runner exit. A failed settlement must surface even
	// when the agent cannot append the diagnostic to its own log.
	w := observeOnce(ctx, *processLimit, processTimeout)
	_, err = agent.Client.Process(w.ctx, lost.ID, client.ProcessOptions{Wait: true, WaitTimeout: 2 * time.Second})
	w.cancel()
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	if !strings.Contains(err.Error(), "verdict.json") {
		t.Fatalf("missing verdict diagnostic: %v", err)
	}
	_, err = agent.Client.Process(ctx, lost.ID, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	_, err = agent.Client.ProcessPage(ctx, client.ProcessPageOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	_, _, err = agent.Client.StartProcess(ctx, last, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	changed := last
	changed.Argv = steps("exit:9")
	_, _, err = agent.Client.StartProcess(ctx, changed, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusConflict, "request_id_reused")
	agent.Stop()
	requireLocal(t, filepath.Join(agent.StateDir, "processes", lost.ID, "runner.ndjson"), "")
	if err := os.Remove(filler); err != nil {
		t.Fatal(err)
	}
	recovered := startAgent(t, state)
	interrupted := waitFinished(t, recovered, lost.ID)
	requireInterrupted(t, interrupted, client.InterruptRunnerLost)
	if interrupted.StartedAt != nil || interrupted.RequestID != last.RequestID {
		t.Fatalf("unexpected start time %v or request ID %q", interrupted.StartedAt, interrupted.RequestID)
	}
	requireExited(t, waitFinished(t, recovered, first.ID), 6)
	if got := readOutput(t, recovered, first.ID, client.Stdout, client.OutputOptions{}); got != "prefix" {
		t.Fatalf("stdout %q", got)
	}
	requireRepeat(t, recovered, prior, first.ID)
	requireRepeat(t, recovered, last, lost.ID)
	_, _, err = recovered.Client.StartProcess(ctx, changed, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusConflict, "request_id_reused")
	requireIDs(t, "after restart", list(t, recovered, client.ProcessFilter{}), first.ID, lost.ID)
	fresh := startProcess(t, recovered, client.StartRequest{ExpectedInstanceID: recovered.InstanceID, RequestID: "fresh", Argv: steps("exit:0")})
	requireExited(t, waitFinished(t, recovered, fresh.ID), 0)
	requireLocal(t, marks, "run\n")
	requireLocal(t, lastMark, "run\n")
	if _, err := os.Stat(blockedMark); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("blocked marker stat: %v", err)
	}
	t.Log("one execution per accepted ID, retained exit 6 and stdout, lost stderr, unrecorded execution interrupted, new command exited 0")
}

// TestFullStateInodes leaves room for a request but no runner log, lock
// or verdict. A missing lock file must not look like a live runner.
func TestFullStateInodes(t *testing.T) {
	covers(t, "QA-1", "PROC-2", "ADR 0012", "ADR 0027", "ADR 0029")
	mark := filepath.Join(t.TempDir(), "runs")
	dir, fsid := stateTmpfs(t, filepath.Dir(mark))
	agent := startAgent(t, withSetting("state_dir", filepath.Join(dir, "state")))
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		t.Fatal(err)
	}
	// The first request creates processes/, its own directory and request.json.
	if fs.Fsid != fsid || fs.Files != 48 || fs.Ffree < 6 || fs.Ffree > 48 {
		t.Fatal("need a disposable tmpfs with nr_inodes=48")
	}
	for i := uint64(3); i < fs.Ffree; i++ {
		writeLocal(t, filepath.Join(dir, strconv.FormatUint(i, 10)), "")
	}
	ctx := caseContext(t)
	req := client.StartRequest{ExpectedInstanceID: agent.InstanceID, RequestID: "last-inode", Argv: steps("mark:"+mark, "exit:5")}
	_, _, err := agent.Client.StartProcess(ctx, req, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	if !strings.Contains(err.Error(), "verdict.json") {
		t.Fatalf("expected failure saving launch verdict: %v", err)
	}
	_, _, err = agent.Client.StartProcess(ctx, req, client.ProcessOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	if !strings.Contains(err.Error(), "runner.lock") {
		t.Fatalf("expected failure creating lock: %v", err)
	}
	_, err = agent.Client.ProcessPage(ctx, client.ProcessPageOptions{})
	requireErrorCode(t, err, http.StatusInternalServerError, "disk_full")
	for _, name := range []string{"3", "4", "5"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	p, created, err := agent.Client.StartProcess(ctx, req, client.ProcessOptions{})
	if err != nil || created || p.RequestID != req.RequestID {
		t.Fatalf("repeat after freeing inodes: %+v, created %v, error %v", p, created, err)
	}
	requireInterrupted(t, p, client.InterruptRunnerLost)
	if _, err := os.Stat(mark); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlaunched command marker stat: %v", err)
	}
}

const stateTmpfsSize = 4 << 20

func stateTmpfs(t *testing.T, scratch string) (string, unix.Fsid) {
	t.Helper()
	root := os.Getenv("REMOTE_AGENT_STATE_TMPFS")
	if root == "" {
		t.Skip("needs an empty disposable 4 MiB tmpfs")
	}
	var fs, outside unix.Statfs_t
	if err := unix.Statfs(root, &fs); err != nil {
		t.Fatal(err)
	}
	if err := unix.Statfs(scratch, &outside); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(root) || fs.Type != unix.TMPFS_MAGIC || fs.Blocks*uint64(fs.Bsize) != stateTmpfsSize ||
		fs.Bavail != fs.Blocks || fs.Fsid == outside.Fsid || len(namesIn(t, root)) != 0 {
		t.Fatal("need a separate empty 4 MiB tmpfs with evidence elsewhere")
	}
	dir, err := os.MkdirTemp(root, "case-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir, fs.Fsid
}

func leaveOnePage(t *testing.T, dir string, fsid unix.Fsid) string {
	t.Helper()
	var fs unix.Statfs_t
	// Leave one page for request.json. tmpfs can still create empty files.
	filler := filepath.Join(dir, "filler")
	if err := unix.Statfs(dir, &fs); err != nil {
		t.Fatal(err)
	}
	if fs.Fsid != fsid || fs.Bavail < 2 || fs.Bavail > stateTmpfsSize/uint64(fs.Bsize) {
		t.Fatal("unexpected filesystem or available space")
	}
	if err := os.WriteFile(filler, make([]byte, (fs.Bavail-1)*uint64(fs.Bsize)), 0600); err != nil {
		t.Fatal(err)
	}
	return filler
}
