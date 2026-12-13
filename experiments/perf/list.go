package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
)

func (e *experiment) measureList(ctx context.Context, a agent) error {
	store := process.NewStore(a.layout.ProcessesDir())
	var generator process.IDs
	var ids []string
	for _, size := range []int{1000, 5000, 40000} {
		prefix := fmt.Sprintf("list_%d", size)
		for len(ids) < size {
			now := time.Now().UTC().Truncate(time.Millisecond)
			id := generator.Next(now)
			if err := finishedRecord(store, id, now); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		for _, page := range []struct {
			name            string
			opts            client.ProcessPageOptions
			count, examined int
		}{
			{"default", client.ProcessPageOptions{}, 100, 100},
			{"maximum", client.ProcessPageOptions{Limit: 1000}, 1000, 1000},
			{"running", client.ProcessPageOptions{Filter: client.ProcessFilter{State: client.StateRunning}}, 0, 1000},
			{"after", client.ProcessPageOptions{After: ids[size-1]}, 0, size},
		} {
			name := prefix + "_" + page.name + "_ms"
			for i := -warmups; i < observations; i++ {
				start := time.Now()
				got, err := a.ProcessPage(ctx, page.opts)
				elapsed := time.Since(start)
				if err != nil {
					return err
				}
				if err := checkPage(got, ids, page.count, page.examined); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				if i >= 0 {
					e.Samples[name] = append(e.Samples[name], ms(elapsed))
				}
			}
		}
	}
	return nil
}

func finishedRecord(store *process.Store, id string, now time.Time) error {
	req := process.Request{Argv: []string{"testprog", "steps", "exit:0"}}
	if err := req.Normalize(); err != nil {
		return err
	}
	dir, err := store.Create(id, &req, now, "experiment")
	if err != nil {
		return err
	}
	// The runner opens both captures by default, even for a silent command.
	// Missing files would make listing measure failed stat calls.
	for _, path := range []string{dir.StdoutFile(), dir.StderrFile()} {
		if err := os.WriteFile(path, nil, state.FileMode); err != nil {
			return err
		}
	}
	journal, err := process.OpenJournal(dir)
	if err != nil {
		return err
	}
	err = journal.Append(process.Started(now, 2, 1))
	if err == nil {
		err = journal.Append(process.Exited(now, 0))
	}
	return errors.Join(err, journal.Close())
}

func checkPage(got *client.ProcessPage, ids []string, count, examined int) error {
	var next string
	if examined < len(ids) {
		next = ids[examined-1]
	}
	if len(got.Processes) != count || got.Next != next {
		return fmt.Errorf("got %d processes and next %q, want %d and %q", len(got.Processes), got.Next, count, next)
	}
	for i, p := range got.Processes {
		if p.ID != ids[i] || p.State != client.StateFinished || p.Outcome != client.OutcomeExited {
			return fmt.Errorf("unexpected record %d", i)
		}
	}
	return nil
}
