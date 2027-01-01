package acceptance

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/client"
)

var measureProc9Load = flag.Bool("measure-proc9-load", false, "measure completion latency during downloads and disk writes")

// TestProcessCompletionUnderLoad measures storage and transfer interference
// separately. Only the idle qualification imposes a one-second limit.
func TestProcessCompletionUnderLoad(t *testing.T) {
	covers(t, "PROC-9", "PERF-1", "QA-1", "ADR 0016", "ADR 0022", "ADR 0044")
	if !*measureProc9Load {
		t.Skip("run alone with -measure-proc9-load")
	}
	bothModes(t, func(t *testing.T, mode agentMode) {
		t.Run("download", func(t *testing.T) {
			agent := mode.start(t)
			const size = 8 << 20
			path := filepath.Join(t.TempDir(), "download")
			if err := os.WriteFile(path, make([]byte, size), 0600); err != nil {
				t.Fatal(err)
			}
			delay := waitForCompletion(t, agent, func(ctx context.Context) error {
				body, err := agent.Client.ReadFile(ctx, path, client.ReadFileOptions{})
				if err != nil {
					return err
				}
				n, err := io.Copy(io.Discard, body)
				if err := errors.Join(err, body.Close()); err != nil {
					return err
				}
				if n != size {
					return fmt.Errorf("downloaded %d bytes, want %d", n, size)
				}
				return nil
			})
			if delay < 0 {
				t.Errorf("negative completion latency %s", delay)
			}
		})
		t.Run("disk", func(t *testing.T) {
			agent := mode.start(t)
			file, err := os.CreateTemp(t.TempDir(), "disk")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := file.Close(); err != nil {
					t.Error(err)
				}
			}()
			block := make([]byte, 256<<10)
			delay := waitForCompletion(t, agent, func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(10 * time.Millisecond):
				}
				if _, err := file.WriteAt(block, 0); err != nil {
					return err
				}
				return file.Sync()
			})
			if delay < 0 {
				t.Errorf("negative completion latency %s", delay)
			}
		})
	})
}

func startCompletionLoad(t *testing.T, load func(context.Context) error, operations *atomic.Uint64) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	if err := load(ctx); err != nil {
		cancel()
		t.Fatalf("starting load: %v", err)
	}

	var finish atomic.Bool
	done := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			// Check before starting so an operation already in flight at
			// client receipt cannot satisfy the post-reply control.
			last := finish.Load()
			if err := load(ctx); err != nil {
				done <- err
				return
			}
			operations.Add(1)
			if last {
				break
			}
		}
		done <- ctx.Err()
	}()
	return func() {
		defer cancel()
		finish.Store(true)
		if err := <-done; err != nil {
			t.Errorf("running load: %v", err)
		}
	}
}
