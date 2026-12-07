package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// ListenInfo is the content of listen.json. The file is part of the
// documented contract (ADR 0022): anything that starts an agent on port 0
// reads it to find the port.
//
// The file can outlive its agent, because an agent that is killed does not
// remove it. The process ID and start time let a reader tell.
type ListenInfo struct {
	// Address is the address the agent is bound to, as "ip:port".
	Address string `json:"address"`
	// PID is the agent's process ID.
	PID int `json:"pid"`
	// StartedAt is the agent's start time, the same value GET /v1/agent
	// reports.
	StartedAt time.Time `json:"started_at"`
}

// WriteListenFile writes listen.json, replacing one left by an earlier agent.
func WriteListenFile(layout Layout, info ListenInfo) error {
	data, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("listen file: %w", err)
	}
	if err := writeFileAtomic(layout.ListenFile(), append(data, '\n')); err != nil {
		return fmt.Errorf("listen file: %w", err)
	}
	return nil
}

// writeFileAtomic writes data under a temporary name and renames it to path,
// so that a reader sees either the previous content or all of the new
// content, never a part.
//
// The temporary name carries the process ID. Two agents can share a state
// location for a moment during an update (ADR 0013), and each must write its
// own temporary file.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	temporary := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	if err := os.WriteFile(temporary, data, fileMode); err != nil {
		return err
	}
	if err := renameReplacing(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

const (
	// renameRetryFor is how long a failing rename is tried again on Windows.
	renameRetryFor = 2 * time.Second
	// renameRetryPause is the pause between two tries.
	renameRetryPause = 20 * time.Millisecond
)

// renameReplacing renames from to to, replacing a file that is already there.
//
// On Windows the rename fails while any process has the old file open, even
// just to read it, and a reader that polls the file has it open for a moment
// at a time. Such a failure passes by itself, so the rename is tried again
// for a short while. Elsewhere a rename never fails for that reason, and an
// error is returned at once.
func renameReplacing(from, to string) error {
	deadline := time.Now().Add(renameRetryFor)
	for {
		err := os.Rename(from, to)
		if err == nil || runtime.GOOS != "windows" || time.Now().After(deadline) {
			return err
		}
		time.Sleep(renameRetryPause)
	}
}
