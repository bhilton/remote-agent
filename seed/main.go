package main

import (
	"errors"
	"fmt"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/state"
	"os"
	"time"
)

func main() {
	store := process.NewStore(os.Args[1])
	var ids process.IDs
	for range 5000 {
		now := time.Now().UTC().Truncate(time.Millisecond)
		if err := finishedRecord(store, ids.Next(now), now); err != nil {
			panic(err)
		}
	}
	fmt.Println("seeded")
}
func finishedRecord(store *process.Store, id string, now time.Time) error {
	req := process.Request{RequestID: id, Argv: []string{"testprog", "steps", "exit:0"}}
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
