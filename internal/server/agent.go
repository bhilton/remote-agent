package server

import (
	"net/http"
	"time"
)

// AgentInfo is the body of GET /v1/agent. The values are fixed at start.
type AgentInfo struct {
	// Version is the agent's version.
	Version string `json:"version"`
	// OS is the operating system the agent runs on, as Go names it
	// ("linux", "windows", "darwin").
	OS string `json:"os"`
	// Arch is the processor architecture, as Go names it ("amd64", "arm64").
	Arch string `json:"arch"`
	// StartedAt is when this agent process started, in UTC.
	StartedAt time.Time `json:"started_at"`
	// DeveloperMode is true when authentication and encryption are off.
	DeveloperMode bool `json:"developer_mode"`
}

func agentHandler(info AgentInfo) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, info)
	}
}
