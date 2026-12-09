//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

// scopePollInterval is how often enterScope looks at its control group
// while systemd carries out the request.
const scopePollInterval = 2 * time.Millisecond

// enterScope asks systemd, over conn, for a transient scope unit with the
// given name that takes over the calling process, and returns once the
// process is in it. It is what "systemd-run --scope" does for itself before
// it starts a program, made from inside a Go program without cgo.
//
// The answer to the request names a job, and the process is moved when that
// job runs. Rather than wait for the job's signal, which needs a
// subscription and a match rule, it reads /proc/self/cgroup until the file
// names the scope: that is the fact the caller depends on. limit bounds the
// request and the wait together.
//
// The unit name must end in ".scope" and must not be in use: the request
// asks systemd to fail rather than replace a unit. An error that systemd
// answered with keeps its D-Bus error name and message (see dbusErrorOf).
func enterScope(conn *dbus.Conn, name, description string, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	properties := scopeProperties(os.Getpid(), description)
	var job dbus.ObjectPath
	call := conn.Object(systemdBusName, systemdObject).CallWithContext(ctx,
		startTransient, 0, name, "fail", properties, []auxiliaryUnit{})
	if err := call.Store(&job); err != nil {
		if errorName, _, ok := dbusErrorOf(err); ok {
			return fmt.Errorf("StartTransientUnit %s: %s: %w", name, errorName, err)
		}
		return fmt.Errorf("StartTransientUnit %s: %w", name, err)
	}
	for {
		group := cgroupOf(os.Getpid())
		if inScope(group, name) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("systemd accepted %s (job %s), but after %s the process is still in %q",
				name, job, limit, group)
		case <-time.After(scopePollInterval):
		}
	}
}
