package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// procStat is what the experiment reads from /proc/<pid>/stat.
type procStat struct {
	// State is the state letter: 'R', 'S', 'Z' for a process that has ended
	// and was not yet waited for, and so on.
	State byte
	// Parent is the process ID of the parent.
	Parent int
	// StartTime is when the process started, in clock ticks since boot.
	// Together with the process ID it names one process: the ID alone is
	// given to another process once this one is gone.
	StartTime uint64
}

// parseStat reads the content of /proc/<pid>/stat.
//
// The second field is the program name in parentheses, and a name may hold
// spaces and parentheses of its own. The fields that follow are therefore
// counted from the last closing parenthesis, not from the start.
func parseStat(content string) (procStat, error) {
	end := strings.LastIndexByte(content, ')')
	if end < 0 {
		return procStat{}, errors.New("stat: no program name")
	}
	// After the name: state (field 3), parent (4), ..., start time (22).
	fields := strings.Fields(content[end+1:])
	const stateAt, parentAt, startAt = 0, 1, 19
	if len(fields) <= startAt || len(fields[stateAt]) != 1 {
		return procStat{}, fmt.Errorf("stat: %d fields after the program name", len(fields))
	}
	parent, err := strconv.Atoi(fields[parentAt])
	if err != nil {
		return procStat{}, fmt.Errorf("stat: parent: %w", err)
	}
	start, err := strconv.ParseUint(fields[startAt], 10, 64)
	if err != nil {
		return procStat{}, fmt.Errorf("stat: start time: %w", err)
	}
	return procStat{State: fields[stateAt][0], Parent: parent, StartTime: start}, nil
}

// parseCgroup returns the control group of a process from the content of
// /proc/<pid>/cgroup. Only the unified hierarchy (cgroup v2) is read, whose
// line starts with "0::". systemd places units there.
func parseCgroup(content string) (string, error) {
	for line := range strings.SplitSeq(content, "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			return path, nil
		}
	}
	return "", errors.New("cgroup: no line for the unified hierarchy")
}

// parseIgnoredSignals returns the mask of ignored signals from the content
// of /proc/<pid>/status. Signal n is ignored when bit n-1 is set.
func parseIgnoredSignals(status string) (uint64, error) {
	for line := range strings.SplitSeq(status, "\n") {
		if value, ok := strings.CutPrefix(line, "SigIgn:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			if err != nil {
				return 0, fmt.Errorf("status: SigIgn: %w", err)
			}
			return mask, nil
		}
	}
	return 0, errors.New("status: no SigIgn line")
}

// ignores reports whether a mask from parseIgnoredSignals has the signal
// with the given number.
func ignores(mask uint64, signal int) bool {
	return mask&(1<<(signal-1)) != 0
}

// parseProperties reads the output of "systemctl show", one NAME=VALUE per
// line.
func parseProperties(output string) map[string]string {
	properties := make(map[string]string)
	for line := range strings.SplitSeq(output, "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			properties[name] = value
		}
	}
	return properties
}
