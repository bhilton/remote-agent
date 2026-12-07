//go:build windows

package runner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TEMPORARY, removed before the change is ready: measures what the job
// object reports at the moment the runner counts leftover processes, which
// is right after waiting for the command has returned.

// probeSample is what the job said at one moment.
type probeSample struct {
	after      time.Duration
	accounting jobAccounting
	ids        []uint32
	// counted is what the runner now takes as the number of processes.
	counted int
}

func (s probeSample) String() string {
	return fmt.Sprintf("+%s active=%d total=%d ids=%v counted=%d", s.after, s.accounting.ActiveProcesses, s.accounting.TotalProcesses, s.ids, s.counted)
}

func probeTake(tree *tree, since time.Time) probeSample {
	var s probeSample
	_ = tree.query(windows.JobObjectBasicAccountingInformation, unsafe.Pointer(&s.accounting), unsafe.Sizeof(s.accounting))
	s.ids, _, _ = tree.processIDs()
	s.counted = tree.count()
	s.after = time.Since(since)
	return s
}

// probeResult is one command with one child that outlives it.
type probeResult struct {
	commandPID, childPID uint32
	first                probeSample
	// settled is the first sample with one active process, and changes are
	// the samples in between at which something changed.
	settled probeSample
	changes []probeSample
	names   map[uint32]string
	err     error
}

func probeImageName(pid uint32) string {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "cannot open: " + err.Error()
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, 1024)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return "no name: " + err.Error()
	}
	var code uint32
	_ = windows.GetExitCodeProcess(handle, &code)
	return fmt.Sprintf("%s (exit code %d)", filepath.Base(windows.UTF16ToString(buffer[:size])), code)
}

func probeOnce(scratch string) (result probeResult) {
	ready, pidFile := filepath.Join(scratch, "ready"), filepath.Join(scratch, "pid")
	child := "pid:" + pidFile + "|touch:" + ready + "|await:" + filepath.Join(scratch, "never")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), commandVar+"=spawn:"+child+";await:"+ready+";exit:4")
	prepareTree(cmd)
	if err := cmd.Start(); err != nil {
		result.err = err
		return result
	}
	tree, err := newTree(cmd)
	if err != nil {
		result.err = err
		return result
	}
	defer tree.close()
	defer func() {
		_ = tree.kill()
		waitGone(tree, killWait)
	}()
	result.commandPID = uint32(cmd.Process.Pid)

	// This is the order of the runner: wait for the command, then count.
	_ = cmd.Wait()
	ended := time.Now()
	result.first = probeTake(tree, ended)

	if text, err := os.ReadFile(pidFile); err == nil {
		pid, _ := strconv.Atoi(strings.TrimSpace(string(text)))
		result.childPID = uint32(pid)
	}
	result.names = map[uint32]string{}
	for _, id := range result.first.ids {
		if id != result.childPID {
			result.names[id] = probeImageName(id)
		}
	}
	last := result.first
	for last.accounting.ActiveProcesses != 1 && time.Since(ended) < 5*time.Second {
		next := probeTake(tree, ended)
		if next.accounting.ActiveProcesses != last.accounting.ActiveProcesses || !slices.Equal(next.ids, last.ids) {
			result.changes = append(result.changes, next)
		}
		last = next
	}
	result.settled = last
	return result
}

func TestProbeWhatTheJobCountsAfterTheCommandExited(t *testing.T) {
	if os.Getenv("RUNNER_TEST_PROBE") == "" {
		t.Skip("the probe runs only where it is asked for")
	}
	const rounds = 150
	workers := 2 * runtime.NumCPU()
	results := make(chan probeResult, rounds*workers)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for range rounds {
				scratch, err := os.MkdirTemp("", "probe")
				if err != nil {
					results <- probeResult{err: err}
					continue
				}
				results <- probeOnce(scratch)
				_ = os.RemoveAll(scratch)
			}
		}()
	}
	group.Wait()
	close(results)

	total, failed, exact, tooMany, withCommand, moreThanTwo, never, miscounted := 0, 0, 0, 0, 0, 0, 0, 0
	var slowest time.Duration
	shown := 0
	for r := range results {
		total++
		if r.err != nil {
			failed++
			t.Logf("could not run: %v", r.err)
			continue
		}
		if r.first.accounting.TotalProcesses > 2 {
			moreThanTwo++
		}
		if r.first.counted != 1 {
			miscounted++
			t.Logf("MISCOUNTED: command %d, child %d: first %v; changes %v", r.commandPID, r.childPID, r.first, r.changes)
		}
		if r.first.accounting.ActiveProcesses == 1 {
			exact++
			continue
		}
		tooMany++
		if slices.Contains(r.first.ids, r.commandPID) {
			withCommand++
		}
		if r.settled.accounting.ActiveProcesses != 1 {
			never++
		}
		slowest = max(slowest, r.settled.after)
		if shown < 25 {
			shown++
			t.Logf("command %d, child %d: first %v; other ids %v; changes %v; settled %v",
				r.commandPID, r.childPID, r.first, r.names, r.changes, r.settled)
		}
	}
	t.Logf("%d commands (%d could not run), %d workers on %d CPUs", total, failed, workers, runtime.NumCPU())
	t.Logf("right after the wait: one active process %d times, more than one %d times", exact, tooMany)
	t.Logf("of those %d: the list of the job held the command's own ID %d times; the count never came down to one %d times; the longest it took was %s",
		tooMany, withCommand, never, slowest)
	t.Logf("the job ever held more than two processes %d times", moreThanTwo)
	t.Logf("the runner's count, taken after the job's, was not one %d times", miscounted)
}
