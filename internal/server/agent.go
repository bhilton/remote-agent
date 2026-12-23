package server

import (
	"net/http"
	"time"
)

// AgentInfo is the body of GET /v1/agent.
type AgentInfo struct {
	// Version is the agent's version.
	Version string `json:"version"`
	// OS is the operating system the agent runs on, as Go names it
	// ("linux", "windows", "darwin").
	OS string `json:"os"`
	// Arch is the processor architecture, as Go names it ("amd64", "arm64").
	Arch string `json:"arch"`
	// InstanceID identifies one serving lifetime (ADR 0053).
	InstanceID string `json:"instance_id"`
	// StartedAt is when this agent process started, in UTC.
	StartedAt time.Time `json:"started_at"`
	// DeveloperMode is true when authentication and encryption are off.
	DeveloperMode bool `json:"developer_mode"`
	// RequestIndexComplete reports whether startup recovered all request identities.
	RequestIndexComplete bool `json:"request_index_complete"`
	// ProcessContainment names the mechanism selected for new commands.
	ProcessContainment string `json:"process_containment"`
	// ProcessContainmentAvailable records the startup check for that mechanism.
	ProcessContainmentAvailable bool `json:"process_containment_available"`
	// ProcessCleanupReady reports whether outstanding work permits new commands.
	ProcessCleanupReady bool `json:"process_cleanup_ready"`
	// BootID identifies the running session of the operating system
	// (ADR 0023). It is empty when the agent could not read it.
	BootID string `json:"boot_id"`
	// BootMode is "normal", "safe" or "recovery".
	BootMode string `json:"boot_mode"`
	// OSDistribution is the Linux distribution identifier, such as ubuntu.
	OSDistribution string `json:"os_distribution,omitempty"`
	// OSVersion is the Linux distribution release, Windows major.minor.build or macOS product version.
	OSVersion string `json:"os_version,omitempty"`
	// User is the effective account name, qualified on Windows when available.
	User string `json:"user,omitempty"`
	// Elevated reports whether the Windows process token is elevated or the Unix effective UID is zero.
	Elevated *bool `json:"elevated,omitempty"`
	// Cwd is the absolute working directory inherited by commands that omit cwd.
	Cwd string `json:"cwd,omitempty"`
	// StateDir is the absolute configured directory for agent state.
	StateDir string `json:"state_dir,omitempty"`
	// TempDir is the absolute default temporary directory at startup.
	TempDir string `json:"temp_dir,omitempty"`
}

func (a *api) getAgent(w http.ResponseWriter, r *http.Request) {
	if _, err := queryOf(r); err != nil {
		a.fail(w, err)
		return
	}
	info := a.info
	if a.processes != nil {
		info.ProcessCleanupReady = a.processes.CleanupReady()
	}
	writeJSON(w, http.StatusOK, info)
}
