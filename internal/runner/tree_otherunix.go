//go:build unix && !linux && !darwin

package runner

import "errors"

// groupMembers is not implemented for this operating system, which is not
// one the agent is built for. The caller then counts a group that is alive
// as one process.
func groupMembers(group int) (int, error) {
	return 0, errors.New("counting the processes of a group is not supported on this operating system")
}
