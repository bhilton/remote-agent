package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/process"
)

type counters struct {
	cpu      time.Duration
	resident int64
}

type window struct {
	ElapsedMS, CPUMS, CPUPercent float64
	ResidentBytes                int64
}

func (e *experiment) measureResources(ctx context.Context) error {
	e.Resources = make(map[string][]window)
	for _, count := range []int{0, 1, 5} {
		if err := e.withAgent(ctx, func(ctx context.Context, a agent) error {
			return e.idle(ctx, a, count)
		}); err != nil {
			return fmt.Errorf("idle with %d commands: %w", count, err)
		}
	}
	for _, files := range []int{1, 200, 20000} {
		if err := e.withAgent(ctx, func(ctx context.Context, a agent) error {
			return e.follow(ctx, a, files)
		}); err != nil {
			return fmt.Errorf("follow with %d files: %w", files, err)
		}
	}
	return nil
}

func (e *experiment) idle(ctx context.Context, a agent, count int) (result error) {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	pids := map[string]int{"agent": a.pid}
	for i := range count {
		p, created, err := a.StartProcess(ctx, client.StartRequest{ExpectedInstanceID: a.ready.InstanceID, Argv: []string{self, "sleep"}, GraceSeconds: client.Seconds(0)}, client.ProcessOptions{})
		if err != nil {
			return err
		}
		if !created {
			return errors.New("sleeper was not created")
		}
		defer func() {
			// A normal exit here means the sleeper ran out before the end.
			result = errors.Join(result, stop(ctx, a, p.ID))
		}()
		pid, err := runnerPID(ctx, a, p)
		if err != nil {
			return err
		}
		pids[fmt.Sprintf("runner_%d", i+1)] = pid
	}
	return e.observe(ctx, fmt.Sprintf("idle_%d", count), pids)
}

func stop(ctx context.Context, a agent, id string) error {
	if _, _, err := a.StopProcess(ctx, id); err != nil {
		return err
	}
	p, err := a.Process(ctx, id, client.ProcessOptions{Wait: true})
	if err != nil {
		return err
	}
	if p.Outcome != client.OutcomeStopped {
		return fmt.Errorf("sleeper ended unexpectedly: %s", p.Outcome)
	}
	// A recorded outcome can precede runner exit. Removal waits for the
	// runner to close its files before Windows can delete the scratch tree.
	return a.DeleteProcess(ctx, id)
}

func runnerPID(ctx context.Context, a agent, p *client.Process) (int, error) {
	deadline := time.Now().Add(time.Minute)
	for p.State == client.StateAccepted && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		var err error
		p, err = a.Process(ctx, p.ID, client.ProcessOptions{})
		if err != nil {
			return 0, err
		}
	}
	if p.State != client.StateRunning {
		return 0, fmt.Errorf("sleeper state %s", p.State)
	}
	f, err := os.Open(filepath.Join(a.layout.ProcessesDir(), p.ID, "runner.ndjson"))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var event process.Event
	if err := json.NewDecoder(f).Decode(&event); err != nil {
		return 0, err
	}
	if event.Event != "started" || event.PID != p.PID || event.RunnerPID <= 0 || event.RunnerPID == p.PID {
		return 0, errors.New("invalid runner start event")
	}
	return event.RunnerPID, nil
}

func (e *experiment) follow(ctx context.Context, a agent, files int) error {
	dir := filepath.Join(a.root, "logs")
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	pending := make(map[string]bool)
	for i := range files {
		name := fmt.Sprintf("%d", i)
		if files != 20000 || i == 0 {
			name += ".log"
			pending[filepath.Join(dir, name)] = true
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	stream, err := a.Follow(ctx, client.FollowOptions{Paths: []string{filepath.Join(dir, "*.log")}})
	if err != nil {
		return err
	}
	defer stream.Close()
	for len(pending) > 0 {
		if err := nextQuietBatch(stream, pending); err != nil {
			return err
		}
	}
	// A broken stream must invalidate even the final window. Join the
	// reader after cancellation so no pending error is lost.
	done := make(chan error, 1)
	go func() {
		defer cancel()
		for {
			if err := nextQuietBatch(stream, pending); err != nil {
				done <- err
				return
			}
		}
	}()
	err = e.observe(ctx, fmt.Sprintf("follow_%d", files), map[string]int{"agent": a.pid})
	cancel()
	if readErr := <-done; !errors.Is(readErr, context.Canceled) {
		return errors.Join(err, readErr)
	}
	return err
}

func nextQuietBatch(stream *client.FollowStream, pending map[string]bool) error {
	batch, err := stream.Next()
	if err != nil {
		return err
	}
	for _, event := range batch.Events {
		if event.Event != client.FollowFound || !pending[event.Path] {
			return fmt.Errorf("unexpected follow event %q: %s", event.Event, event.Message)
		}
		delete(pending, event.Path)
	}
	return nil
}

func (e *experiment) observe(ctx context.Context, name string, pids map[string]int) error {
	last := make(map[string]counters)
	var start time.Time
	for i := 0; i <= 3; i++ {
		if i != 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(30 * time.Second):
			}
		}
		now := time.Now()
		for role, pid := range pids {
			current, err := readCounters(pid)
			if err != nil {
				return fmt.Errorf("%s: %w", role, err)
			}
			if i > 0 {
				w, err := usage(last[role], current, now.Sub(start))
				if err != nil {
					return err
				}
				key := name + "_" + role
				e.Resources[key] = append(e.Resources[key], w)
			}
			last[role] = current
		}
		start = now
	}
	return nil
}

func usage(before, after counters, elapsed time.Duration) (window, error) {
	cpu := after.cpu - before.cpu
	if elapsed <= 0 || cpu < 0 || after.resident <= 0 {
		return window{}, errors.New("invalid resource counters")
	}
	return window{ms(elapsed), ms(cpu), 100 * float64(cpu) / float64(elapsed), after.resident}, nil
}

type batchCPU struct {
	MS, MSPerGiB, MSPerRequest float64
	BelowResolution            bool
}

func (e *experiment) recordCPU(pid int, name string, before counters, gib float64) error {
	after, err := readCounters(pid)
	if err != nil {
		return err
	}
	batch, err := normalizeCPU(before.cpu, after.cpu, gib)
	if err != nil {
		return err
	}
	e.BatchCPU[name] = batch
	return nil
}

// A fresh request batch has no transfer volume. Include HTTP handling
// in its per-request cost, since the counter covers the whole process.
func normalizeCPU(before, after time.Duration, gib float64) (batchCPU, error) {
	if after < before {
		return batchCPU{}, errors.New("decreasing CPU counter")
	}
	b := batchCPU{MS: ms(after - before), BelowResolution: after == before}
	if gib == 0 {
		b.MSPerRequest = b.MS / observations
	} else {
		b.MSPerGiB = b.MS / gib
	}
	return b, nil
}
