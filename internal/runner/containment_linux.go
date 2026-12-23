//go:build linux

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	ownership "github.com/bhilton/remote-agent/internal/cgroup"
	"github.com/bhilton/remote-agent/internal/process"
	"golang.org/x/sys/unix"
)

// ForContainment returns the selected runner, or nil for an unsupported mechanism.
func ForContainment(name string) func(process.Dir, io.Writer) error {
	switch name {
	case "process_group":
		return Run
	case "cgroup":
		return runInCgroup
	}
	return nil
}

const probeTimeout = 5 * time.Second

// CheckContainment verifies the selected mechanism before admitting new commands.
func CheckContainment(ctx context.Context, executable, name string) (err error) {
	if ForContainment(name) == nil {
		return fmt.Errorf("unsupported containment %q", name)
	}
	if name == "process_group" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	parent, err := runnerCgroup()
	if err != nil {
		return err
	}
	path, err := os.MkdirTemp(parent, "probe-")
	if err != nil {
		return err
	}
	defer func() {
		if e := unix.Rmdir(path); e != nil {
			err = errors.Join(err, fmt.Errorf("removing probe cgroup %s: %w", path, e))
		}
	}()
	g := &cgroup{path: path}
	return g.probe(ctx, executable)
}

func (g *cgroup) probe(ctx context.Context, executable string) error {
	cmd := exec.CommandContext(ctx, executable, "containment-probe")
	out, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer out.Close()
	cmd.Stdout = write
	err = g.start(cmd, nil)
	write.Close()
	if err != nil {
		return err
	}

	// A frozen or unsignalable helper must not prevent diagnostics at startup.
	stop := context.AfterFunc(ctx, func() { out.Close() })
	defer stop()
	// On a failed check target only our child, even if membership was wrong.
	err = g.exercise(cmd.Process.Pid, out)
	if err != nil {
		_ = cmd.Process.Kill()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		// Give the kernel a chance to reap before attempting removal.
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
	// CommandContext can also cause SIGKILL. Never credit it to cgroup.kill.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if cmd.ProcessState == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != unix.SIGKILL {
		return fmt.Errorf("expected probe to die from SIGKILL, got %v", waitErr)
	}
	return waitProbeEmpty(ctx, g.populated)
}

// Linux can still count the helper after Wait reports its SIGKILL exit.
func waitProbeEmpty(ctx context.Context, populated func() (bool, error)) error {
	for ctx.Err() == nil {
		busy, err := populated()
		if err != nil {
			return err
		}
		if !busy {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return ctx.Err()
}

func (g *cgroup) requirePopulated() error {
	populated, err := g.populated()
	if err != nil {
		return err
	}
	if !populated {
		return errors.New("probe cgroup is empty before signaling")
	}
	return nil
}

func (g *cgroup) exercise(pid int, out io.Reader) error {
	if err := acknowledgement(out, 'R'); err != nil {
		return fmt.Errorf("probe readiness: %w", err)
	}
	members, err := g.members()
	if err != nil {
		return err
	}
	if len(members) != 1 || !members[pid] {
		return fmt.Errorf("expected only probe PID %d in %s", pid, g.path)
	}
	if err := g.requirePopulated(); err != nil {
		return err
	}
	if err := ownership.TerminateMember(pid, g.path, g.identity); err != nil {
		return fmt.Errorf("sending SIGTERM to probe: %w", err)
	}
	if err := acknowledgement(out, 'T'); err != nil {
		return fmt.Errorf("probe SIGTERM receipt: %w", err)
	}
	return g.kill()
}

func acknowledgement(out io.Reader, want byte) error {
	var b [1]byte
	if _, err := io.ReadFull(out, b[:]); err != nil {
		return err
	}
	if b[0] != want {
		return fmt.Errorf("unexpected probe reply %q", b[0])
	}
	return nil
}

// ProbeHelper acknowledges SIGTERM and stays alive for cgroup.kill.
func ProbeHelper(out io.Writer) error { return probeHelper(out, 2*probeTimeout) }

func probeHelper(out io.Writer, lifetime time.Duration) error {
	// Limit the helper's own lifetime in case the agent disappears.
	timer := time.NewTimer(lifetime)
	defer timer.Stop()
	term := make(chan os.Signal, 1)
	signal.Notify(term, unix.SIGTERM)
	defer signal.Stop(term)
	if _, err := io.WriteString(out, "R"); err != nil {
		return err
	}
	select {
	case <-term:
		if _, err := io.WriteString(out, "T"); err != nil {
			return err
		}
		<-timer.C
	case <-timer.C:
	}
	return errors.New("containment probe timed out")
}
