package acceptance

import (
	"errors"
	"os/exec"
	"sync"
	"testing"
)

// runToExit runs the agent with the given arguments and waits for it to exit
// by itself. It is for cases where the agent must refuse to start.
func runToExit(t *testing.T, args ...string) (exitCode int, stderr string) {
	t.Helper()
	w := observeOnce(caseContext(t), *shutdown, exitTimeout)
	defer w.cancel()
	output := &lockedBuffer{limit: agentStderrLimit}
	cmd := exec.Command(agentBinary, args...)
	cmd.Stderr = output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	a := &Agent{cmd: cmd, t: t, stderr: output, exited: make(chan struct{})}
	var err error
	go func() { err = cmd.Wait(); close(a.exited) }()
	select {
	case <-a.exited:
	case <-w.ctx.Done():
	}
	if w.expired() {
		a.forceExit()
		t.Fatalf("waiting for startup refusal pid %d (%s); stderr:\n%s", cmd.Process.Pid, w, output.String())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("running the agent: %v", err)
	}
	return cmd.ProcessState.ExitCode(), output.String()
}

const agentStderrLimit = 16 << 10

// lockedBuffer collects an agent's stderr while the case reads it.
type lockedBuffer struct {
	mu        sync.Mutex
	buf       []byte
	truncated bool
	limit     int
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	size := b.limit
	n := len(p)
	if excess := len(b.buf) + n - size; size > 0 && excess > 0 {
		b.truncated = true
		if n >= size {
			b.buf = b.buf[:0]
			p = p[n-size:]
		} else {
			b.buf = b.buf[excess:]
		}
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.truncated {
		return "[stderr truncated]\n" + string(b.buf)
	}
	return string(b.buf)
}
