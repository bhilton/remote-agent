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
}

// Agent returns the description of the agent (GET /v1/agent).
func (c *Client) Agent(ctx context.Context) (*AgentInfo, error) {
	var info AgentInfo
	if err := c.getJSON(ctx, "/v1/agent", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}
