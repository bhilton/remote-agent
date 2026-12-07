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
	// SharesJob is true when the starter runs inside a Windows job object
	// that does not let processes leave it. The started process is then a
	// member of that job too, and ends when the job is terminated. Nothing
	// the starter can do changes that; whatever created the job decides. It
	// is always false on other operating systems.
	SharesJob bool
}
