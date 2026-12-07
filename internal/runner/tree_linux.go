package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// groupMembers returns how many running processes belong to the process
// group. Linux has no call for that, so every process in /proc is asked for
// its group.
func groupMembers(group int) (int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	members := 0
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		// A process that ended since the directory was read has no file any
		// more; it is no member then.
		stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		if state, statGroup, ok := parseStat(stat); ok && statGroup == group && state != zombie {
			members++
		}
	}
	return members, nil
}

// zombie is the state of a process that has ended and waits to be collected
// by its parent. It runs nothing and holds nothing.
const zombie = 'Z'

// parseStat reads the state and the process group from the content of
// /proc/<pid>/stat: "pid (name) state parent group ...". The name can hold
// spaces and brackets, so the fields are counted from the last closing
// bracket.
func parseStat(stat []byte) (state byte, group int, ok bool) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, 0, false
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 3 || len(fields[0]) != 1 {
		return 0, 0, false
	}
	group, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return 0, 0, false
	}
	return fields[0][0], group, true
}
