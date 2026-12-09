//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// identity names one process. A process ID is given to another process
// once its owner is gone, and the experiment asks minutes later whether a
// process is still the one it saw, so the start time is kept with the ID.
type identity struct {
	PID       int
	StartTime uint64
}

// identify returns the identity of a running process.
func identify(pid int) (identity, error) {
	stat, err := readStat(pid)
	if err != nil {
		return identity{}, err
	}
	return identity{PID: pid, StartTime: stat.StartTime}, nil
}

// alive reports whether the process still runs. A process that has ended
// and waits for its parent to collect it counts as ended: it runs nothing,
// and after an agent was killed the runner's parent may be slow to collect.
func (id identity) alive() bool {
	stat, err := readStat(id.PID)
	return err == nil && stat.StartTime == id.StartTime && stat.State != 'Z'
}

// group returns the control group of the process, or "" when it is gone.
func (id identity) group() string {
	if !id.alive() {
		return ""
	}
	return cgroupOf(id.PID)
}

// kill ends the process at once, if it is still the same process.
func (id identity) kill() {
	if id.PID > 0 && id.alive() {
		_ = syscall.Kill(id.PID, syscall.SIGKILL)
	}
}

func readStat(pid int) (procStat, error) {
	content, err := os.ReadFile(procPath(pid, "stat"))
	if err != nil {
		return procStat{}, err
	}
	return parseStat(string(content))
}

// cgroupOf returns the control group of a process, or "" when it cannot be
// read, which is the case once the process is gone.
func cgroupOf(pid int) string {
	content, err := os.ReadFile(procPath(pid, "cgroup"))
	if err != nil {
		return ""
	}
	group, err := parseCgroup(string(content))
	if err != nil {
		return ""
	}
	return group
}

// commandLineOf returns the arguments of a process, or nil.
func commandLineOf(pid int) []string {
	content, err := os.ReadFile(procPath(pid, "cmdline"))
	if err != nil || len(content) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(content), "\x00"), "\x00")
}

// programOf returns the short program name of a process, as the kernel
// keeps it, or "".
func programOf(pid int) string {
	content, err := os.ReadFile(procPath(pid, "comm"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}

// ignoresSignal reports whether a process ignores the signal.
func ignoresSignal(pid int, signal syscall.Signal) (bool, error) {
	content, err := os.ReadFile(procPath(pid, "status"))
	if err != nil {
		return false, err
	}
	mask, err := parseIgnoredSignals(string(content))
	if err != nil {
		return false, err
	}
	return ignores(mask, int(signal)), nil
}

// findByCommandLine returns the processes that run the program named
// args[0] with exactly the arguments that follow. The program is compared
// by its file name alone: systemd-run replaces the name it was given with
// the full path before it starts the program.
func findByCommandLine(args ...string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var found []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		line := commandLineOf(pid)
		if len(line) > 0 && filepath.Base(line[0]) == args[0] && slices.Equal(line[1:], args[1:]) {
			found = append(found, pid)
		}
	}
	return found
}

func procPath(pid int, file string) string {
	return fmt.Sprintf("/proc/%d/%s", pid, file)
}

// pollInterval is how often the experiment looks again while it waits.
const pollInterval = 100 * time.Millisecond

// waitFor calls done at intervals until it returns true or the timeout has
// passed, and reports whether it returned true.
func waitFor(timeout time.Duration, done func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if done() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(pollInterval)
	}
}
