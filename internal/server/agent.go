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
	// BootID identifies the running session of the operating system
	// (ADR 0023). It is empty when the agent could not read it.
	BootID string `json:"boot_id"`
	// BootMode is "normal", "safe" or "recovery".
	BootMode string `json:"boot_mode"`
}

func (a *api) getAgent(w http.ResponseWriter, r *http.Request) {
	if _, err := queryOf(r); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.info)
}
