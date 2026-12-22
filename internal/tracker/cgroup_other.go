//go:build !linux

package tracker

// CollectCgroups has no work on systems without Linux cgroups.
func (t *Tracker) CollectCgroups()                        {}
func (t *Tracker) collectCgroups([]string)                {}
func (t *Tracker) reconcileCgroup(string)                 {}
func (t *Tracker) guardWithdrawal(string) (func(), error) { return func() {}, nil }
