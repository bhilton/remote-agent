// Package detach starts a process that is separate from the process that
// starts it. The started process keeps running when its starter exits, is
// killed or is interrupted from its terminal, and it holds none of the
// starter's open files or sockets.
//
// The agent starts every runner this way, so that a tracked process survives
// a restart of the agent (ADR 0003, ADR 0009). How it is done on each
// operating system, and what was measured, is in ADR 0025.
package detach

// Result describes how far the started process is separated from its
// starter.
type Result struct {
	// InJob is true when the started process is a member of a Windows job
	// object, which it can only have inherited from its starter. It then
	// ends when that job is terminated, whatever happens to the starter.
	// Whether a process may leave a job is decided by whatever created the
	// job, not by the starter. It is always false on other operating
	// systems.
	InJob bool
}
