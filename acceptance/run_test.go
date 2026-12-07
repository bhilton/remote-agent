package acceptance

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"sync"
	"testing"
)

// runToExit runs the agent with the given arguments and waits for it to exit
// by itself. It is for cases where the agent must refuse to start.
func runToExit(t *testing.T, args ...string) (exitCode int, stderr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), exitTimeout)
	defer cancel()
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, agentBinary, args...)
	cmd.Stderr = &output
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("the agent was still running after %s; stderr:\n%s", exitTimeout, output.String())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("running the agent: %v", err)
	}
	return cmd.ProcessState.ExitCode(), output.String()
}

// lockedBuffer collects an agent's stderr while the case reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
