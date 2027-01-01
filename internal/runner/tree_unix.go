//go:build unix

package runner

import (
	"errors"
	"os/exec"
	"syscall"
)

// tree is a command and everything it started, as far as the runner can
// follow it: the process group that the command leads (ADR 0014).
//
// A process that the command started is in the group unless it left it,
// which a program does when it makes itself a daemon. Such a process is not
// stopped with the tree (ADR 0018).
type tree struct {
	// group is the ID of the process group, which is the process ID of the
	// command.
	group int
}

// prepareTree makes the command the leader of a new process group.
func prepareTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func launchDefault(cmd *exec.Cmd, r *run) (*started, error) {
	return startTree(cmd, r.request.KeepsLeftovers())
}

func startTree(cmd *exec.Cmd, _ bool) (*started, error) {
	prepareTree(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return startedCommand(cmd, &tree{group: cmd.Process.Pid}), nil
}

func startedCommand(cmd *exec.Cmd, tree processTree) *started {
	return &started{
		pid:  cmd.Process.Pid,
		tree: tree,
		wait: func() exit { return commandExit(cmd, cmd.Wait()) },
	}
}

// requestStop asks every process of the tree to end.
func (t *tree) requestStop() error {
	return t.signal(syscall.SIGTERM)
}

// kill ends every process of the tree at once.
func (t *tree) kill() error {
	return t.signal(syscall.SIGKILL)
}

// signal sends a signal to the group. A group that has no member any more
// is not an error: there is nothing left to signal.
//
// The group ID stays reserved for as long as the group has a member, so the
// signal cannot reach an unrelated process that was given the same number.
// Callers signal only a group that they have just seen alive.
func (t *tree) signal(sig syscall.Signal) error {
	if err := syscall.Kill(-t.group, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// alive reports whether the group still has a member. A member that has
// ended and was not collected by its parent yet counts until it is.
func (t *tree) alive() bool {
	err := syscall.Kill(-t.group, 0)
	// "Not permitted" means there is a member that this account may not
	// signal, which a program that changed its user can be.
	return err == nil || errors.Is(err, syscall.EPERM)
}

// count returns the number of processes of the tree that are running. When
// they cannot be counted, a tree that is alive counts as one.
func (t *tree) count() int {
	members, err := groupMembers(t.group)
	if err == nil {
		return members
	}
	if t.alive() {
		return 1
	}
	return 0
}

// close has nothing to give back.
func (t *tree) close() {}
