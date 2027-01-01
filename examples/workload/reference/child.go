//go:build linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Installers and plugins must exit successfully and leave no helpers.
// For tools the SDK interprets the exit status after confirmed cleanup.
func runChild(ctx context.Context, cmd *exec.Cmd) error {
	_, err := runTool(ctx, cmd, "", 0)
	return err
}

func runTool(ctx context.Context, cmd *exec.Cmd, mode string, limit time.Duration) (out toolOutcome, err error) {
	if err := ctx.Err(); err != nil {
		return out, err
	}
	tree, err := newChildTree()
	if err != nil {
		return out, fmt.Errorf("creating child boundary: %w", err)
	}
	defer func() {
		if closeErr := tree.close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("releasing child boundary: %w", closeErr))
		}
	}()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	wait, err := tree.start(cmd)
	if err != nil {
		return out, err
	}
	return tree.supervise(ctx, wait, mode, time.Now().Add(limit))
}

func (tree childTree) supervise(ctx context.Context, wait func() (int, error), mode string, deadline time.Time) (out toolOutcome, err error) {
	done := make(chan childExit, 1)
	go func() {
		code, waitErr := wait()
		done <- childExit{time.Now(), code, waitErr}
	}()
	// Keep the original process reference through the deadline query.
	// A timed-out wait may still be using the Windows handle.
	defer func() {
		if done == nil {
			err = errors.Join(err, tree.release())
		} else {
			go func() { <-done; tree.release() }()
		}
	}()
	var timer <-chan time.Time
	if mode != "" {
		timer = time.After(time.Until(deadline))
	}
	var exit childExit
	var live bool
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case exit = <-done:
		done = nil
		err = exit.err
	case <-timer:
		live, err = tree.live()
	}
	until := time.Now().Add(5 * time.Second)

	empty := false
	if err == nil {
		if mode == "" {
			empty, err = tree.checkExit(exit.code)
		} else {
			empty, err = tree.stop(live)
		}
	}
	var forceAt time.Time
	if !empty || err != nil {
		out.Forced = true
		forceAt = time.Now()
		err = errors.Join(err, tree.kill())
	}
	if done != nil {
		select {
		case exit = <-done:
			done = nil
			err = errors.Join(err, exit.err)
		case <-time.After(time.Until(until)):
			return out, errors.Join(err, errors.New("child cleanup unconfirmed: wait timed out"))
		}
	}
	if !empty {
		if drained, queryErr := tree.drained(until); !drained || queryErr != nil {
			err = errors.Join(err, errors.New("child cleanup unconfirmed"), queryErr)
		}
	}
	// Both timer and waiter can be ready in the initial select. Use the
	// observation time even if we only received the wait result during cleanup.
	out.Reason = stopReason(mode, deadline, exit.at, live)
	// A tool can return the same code as job termination. Keep it only
	// when it was already gone or the wait was observed before force.
	ambiguous := out.Forced && live && exit.code == forceCode && !exit.at.Before(forceAt)
	if exit.code >= 0 && !ambiguous {
		out.ExitCode = &exit.code
	}
	return out, errors.Join(err, ctx.Err())
}

func (tree childTree) checkExit(code int) (bool, error) {
	if code != 0 {
		return false, fmt.Errorf("child exited with code %d", code)
	}
	// Windows can briefly account for the exited direct child.
	empty, err := tree.drained(time.Now().Add(100 * time.Millisecond))
	if !empty && err == nil {
		return false, errors.New("child tree did not drain on exit")
	}
	return empty, err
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
