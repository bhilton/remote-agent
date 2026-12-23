package client

import (
	"context"
	"time"
)

// AgentInfo describes a running agent, as reported by GET /v1/agent.
// Missing readiness flags decode as false.
type AgentInfo struct {
	// Version is the agent's version.
	Version string `json:"version"`
	// OS is the operating system the agent runs on: "linux", "windows" or
	// "darwin".
	OS string `json:"os"`
	// Arch is the processor architecture: "amd64" or "arm64".
	Arch string `json:"arch"`
	// InstanceID identifies one serving lifetime. Compare only for equality.
	// An empty value means the agent supplied no usable instance identity.
	InstanceID string `json:"instance_id"`
	// StartedAt is when the agent process started, in UTC.
	StartedAt time.Time `json:"started_at"`
	// DeveloperMode is true when the agent serves without authentication
	// and encryption.
	DeveloperMode bool `json:"developer_mode"`
	// RequestIndexComplete reports whether startup accounted for every retained
	// request identity. When false, the agent cannot launch new commands.
	RequestIndexComplete bool `json:"request_index_complete"`
	// ProcessContainment names the mechanism selected for new commands.
	ProcessContainment string `json:"process_containment"`
	// ProcessContainmentAvailable reports startup readiness, not a guarantee
	// that placement will succeed for a particular command.
	ProcessContainmentAvailable bool `json:"process_containment_available"`
	// ProcessCleanupReady reports whether outstanding Linux command groups
	// permit new work now. Healthy running commands can coexist with true.
	ProcessCleanupReady bool `json:"process_cleanup_ready"`
	// BootID identifies the running session of the operating system. It
	// changes when the system is restarted and stays the same across sleep,
	// hibernation and a restart of the agent alone. Compare two values for
	// equality and read nothing else from them. It is empty when the agent
	// could not read it from the operating system.
	BootID string `json:"boot_id"`
	// BootMode is BootModeNormal, BootModeSafe or BootModeRecovery.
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

const (
	// ContainmentCgroup tracks a private Linux cgroup v2 subtree.
	ContainmentCgroup = "cgroup"
	// ContainmentProcessGroup tracks members of the original Unix process group.
	ContainmentProcessGroup = "process_group"
	// ContainmentJobObject tracks members of a Windows job.
	ContainmentJobObject = "job_object"
)

// Boot modes of the system an agent runs on.
const (
	// BootModeNormal is an ordinary start of the installed operating
	// system.
	BootModeNormal = "normal"
	// BootModeSafe means Windows was started in safe mode.
	BootModeSafe = "safe"
	// BootModeRecovery means the agent's configuration says that it runs in
	// a recovery environment.
	BootModeRecovery = "recovery"
)

// Agent returns the description of the agent (GET /v1/agent).
func (c *Client) Agent(ctx context.Context) (*AgentInfo, error) {
	var info AgentInfo
	if err := c.getJSON(ctx, "/v1/agent", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}
