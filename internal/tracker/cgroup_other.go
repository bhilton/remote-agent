//go:build !linux

package tracker

import (
	"context"

	"github.com/bhilton/remote-agent/internal/process"
)

type recoveryQueue struct{}

func (*recoveryQueue) init()                         {}
func (*recoveryQueue) add(string, bool)              {}
func settlementLock(dir process.Dir) (func(), error) { return dir.LockRunner() }

// StartRecovery has no work on systems without Linux cgroups.
func (t *Tracker) StartRecovery(context.Context) func() { return func() {} }
func (t *Tracker) collectCgroups([]string)              {}

func (t *Tracker) guardWithdrawal(string) (func(), error) { return func() {}, nil }

// Cleanup is absent on systems without Linux cgroups.
func (t *Tracker) Cleanup(*process.Process) string { return "" }
