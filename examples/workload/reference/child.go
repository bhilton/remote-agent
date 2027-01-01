//go:build linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// runChild gives each installer a private boundary. Its direct process can
// exit successfully while a helper is still changing the environment.
func runChild(ctx context.Context, cmd *exec.Cmd) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	tree, err := newChildTree()
	if err != nil {
		return fmt.Errorf("creating installer boundary: %w", err)
	}
	defer func() {
		if closeErr := tree.close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("releasing installer boundary: %w", closeErr))
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	wait, err := tree.start(cmd)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- wait() }()
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case err = <-done:
		done = nil
		if err == nil {
			// Windows job accounting may include an already signalled process
			// briefly after wait. Require zero active members before success.
			empty, queryErr := tree.drained(time.Now().Add(100 * time.Millisecond))
			if queryErr == nil && empty {
				return ctx.Err()
			}
			err = errors.Join(errors.New("installer did not drain on exit"), queryErr)
		}
	}
	// Cleanup has a separate bound because the phase deadline may have passed.
	until := time.Now().Add(5 * time.Second)
	err = errors.Join(err, tree.kill())
	if done != nil {
		select {
		case <-done:
		case <-time.After(time.Until(until)):
			return errors.Join(err, errors.New("installer cleanup unconfirmed: wait timed out"))
		}
	}
	empty, queryErr := tree.drained(until)
	if !empty || queryErr != nil {
		return errors.Join(err, errors.New("installer cleanup unconfirmed"), queryErr)
	}
	return err
}

func (tree childTree) drained(until time.Time) (bool, error) {
	for {
		active, err := tree.active()
		if !active || err != nil || time.Now().After(until) {
			return !active, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
