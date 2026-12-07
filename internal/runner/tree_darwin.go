package runner

import "golang.org/x/sys/unix"

// zombie is the state of a process that has ended and waits to be collected
// by its parent (SZOMB). It runs nothing and holds nothing.
const zombie = 5

// groupMembers returns how many running processes belong to the process
// group.
func groupMembers(group int) (int, error) {
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", group)
	if err != nil {
		return 0, err
	}
	members := 0
	for _, process := range processes {
		if process.Proc.P_stat != zombie {
			members++
		}
	}
	return members, nil
}
