package main

import "time"

type toolOutcome struct {
	Reason   string
	ExitCode *int
	Forced   bool
}

type childExit struct {
	at   time.Time
	code int
	err  error
}

// A delayed waiter cannot prove that a duration was reached. Only a
// live process observed at or after the deadline establishes expiry.
func stopReason(mode string, deadline, exited time.Time, live bool) string {
	if !exited.IsZero() && exited.Before(deadline) {
		return "exit"
	}
	if live {
		return mode
	}
	return "uncertain"
}
