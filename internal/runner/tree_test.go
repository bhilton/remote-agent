package runner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
)

// The runner counts what a command left behind right after it has waited for
// the command (ADR 0018). At that moment the tree must count the processes
// that are still running and nothing else: not the command that has just
// exited.
//
// Windows goes on counting a process as a member of its job for a moment
// after the process has exited. When the runner took the job's own count, a
// command that left one process behind was reported with two, and a command
// that left nothing with one. That happened for about one command in a
// hundred on a busy machine, which is why the commands here are many and run
// side by side. Elsewhere the fault has not been seen, and a few commands
// show that the count is right.
func TestTreeCountsOnlyWhatRunsRightAfterTheCommandExited(t *testing.T) {
	commands := 32
	if runtime.GOOS == "windows" && !testing.Short() {
		commands = 480
	}
	base := t.TempDir()
	// More commands at a time than processors, so that a process is at
	// times kept from running in the middle of its exit.
	workers := 2 * runtime.NumCPU()
	numbers := make(chan int)
	var wrong sync.Map
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for number := range numbers {
				// Every other command leaves a process behind.
				leaves := number % 2
				counted, err := countAfterExit(filepath.Join(base, strconv.Itoa(number)), leaves)
				switch {
				case err != nil:
					wrong.Store(number, err.Error())
				case counted != leaves:
					wrong.Store(number, fmt.Sprintf("the tree counted %d processes after the command exited, and the command left %d behind", counted, leaves))
				}
			}
		})
	}
	for number := range commands {
		numbers <- number
	}
	close(numbers)
	group.Wait()

	wrong.Range(func(number, problem any) bool {
		t.Errorf("command %d of %d: %s", number, commands, problem)
		return true
	})
}

// countAfterExit runs a command that leaves the given number of processes
// behind, and returns what its tree counts once the command has been waited
// for, which is when the runner counts. Nothing is left running afterwards.
func countAfterExit(scratch string, leaves int) (counted int, err error) {
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return 0, err
	}
	steps := ""
	for i := range leaves {
		ready := filepath.Join(scratch, "ready"+strconv.Itoa(i))
		steps += "spawn:touch:" + ready + "|await:" + filepath.Join(scratch, "never") + ";await:" + ready + ";"
	}
	cmd := exec.Command(os.Args[0])
	// Without the setting, a binary built with the race detector sleeps for
	// a second before it exits.
	cmd.Env = append(os.Environ(), commandVar+"="+steps+"exit:0", "GORACE=atexit_sleep_ms=0")
	childCmd, err := startTree(cmd, false)
	if err != nil {
		return 0, err
	}
	tree := childCmd.tree
	defer tree.close()
	waited := childCmd.wait()
	counted = tree.count()

	// On Windows a process that is left running keeps the test binary and
	// the scratch directory in use, so they could not be removed.
	if err := tree.kill(); err != nil {
		return counted, fmt.Errorf("ending what the command left behind: %w", err)
	}
	if !waitGone(tree, killWait) {
		return counted, fmt.Errorf("what the command left behind was still there %s after it was killed", killWait)
	}
	if waited.err != nil {
		return counted, fmt.Errorf("the command did not run as told: %w", waited.err)
	}
	if waited.code != 0 {
		return counted, fmt.Errorf("command exited with %d, want zero", waited.code)
	}
	return counted, nil
}
