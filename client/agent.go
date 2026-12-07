package client

import (
	"context"
	"time"
)

// AgentInfo describes a running agent, as reported by GET /v1/agent.
type AgentInfo struct {
	// Version is the agent's version.
	Version string `json:"version"`
	// OS is the operating system the agent runs on: "linux", "windows" or
	// "darwin".
	OS string `json:"os"`
	// Arch is the processor architecture: "amd64" or "arm64".
	Arch string `json:"arch"`
	// StartedAt is when the agent process started, in UTC. It changes when
	// the agent restarts, so a client can use it to notice a restart.
	StartedAt time.Time `json:"started_at"`
	// DeveloperMode is true when the agent serves without authentication
	// and encryption.
	DeveloperMode bool `json:"developer_mode"`
	// BootID identifies the running session of the operating system. It
	// changes when the system is restarted and stays the same across sleep,
	// hibernation and a restart of the agent alone. Compare two values for
	// equality and read nothing else from them. It is empty when the agent
	// could not read it from the operating system.
	BootID string `json:"boot_id"`
	// BootMode is BootModeNormal, BootModeSafe or BootModeRecovery.
	BootMode string `json:"boot_mode"`
}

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
