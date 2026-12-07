// Package buildinfo holds values that are fixed when the binary is built.
package buildinfo

// Version is the agent's version, reported by GET /v1/agent and written to the
// log at start. A release build replaces it with
// -ldflags "-X github.com/bhilton/remote-agent/internal/buildinfo.Version=1.2.3".
// It is a variable, not a constant, because the linker can only set variables.
var Version = "0.0.0-dev"
