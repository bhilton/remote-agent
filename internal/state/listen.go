package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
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
	if err := WriteFileAtomic(layout.ListenFile(), append(data, '\n')); err != nil {
		return fmt.Errorf("listen file: %w", err)
	}
	return nil
}

// WriteFileAtomic writes data under a temporary name and renames it to path,
// so that a reader sees either the previous content or all of the new
// content, never a part. It creates the directory of path when needed.
//
// Every write has a temporary file of its own, so several goroutines and
// several processes may write the same path at the same moment: each write
// succeeds, and the file holds the content of the one that renamed last.
// The temporary name carries the process ID, because two agents can share a
// state location for a moment during an update (ADR 0013), and a number
// that this process uses once.
func WriteFileAtomic(path string, data []byte) error {
	return writeFile(path, data, false)
}

// WriteFileDurable is WriteFileAtomic for a record that must survive a crash
// of the machine right after it was written: the content is flushed to disk
// before the file gets its name. The records of a process are written this
// way; they are a handful of small files per process, so the cost is small
// (ADR 0004 leaves only captured output unflushed).
func WriteFileDurable(path string, data []byte) error {
	return writeFile(path, data, true)
}

// temporaryFiles counts the temporary files this process has named.
var temporaryFiles atomic.Uint64

func writeFile(path string, data []byte, flush bool) error {
	if err := os.MkdirAll(filepath.Dir(path), DirMode); err != nil {
		return err
	}
	// The number keeps two writers in this process apart. With the process
	// ID alone they shared one temporary file: their content mixed, and the
	// one that renamed second found the file gone and failed.
	temporary := fmt.Sprintf("%s.tmp-%d-%d", path, os.Getpid(), temporaryFiles.Add(1))
	if err := writeTemporary(temporary, data, flush); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := RenameReplacing(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func writeTemporary(path string, data []byte, flush bool) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, FileMode)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if flush {
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return err
		}
	}
	return file.Close()
}

const (
	// renameRetryFor is how long a failing rename is tried again on Windows.
	renameRetryFor = 2 * time.Second
	// renameRetryPause is the pause between two tries.
	renameRetryPause = 20 * time.Millisecond
)

// RenameReplacing renames from to to, replacing a file that is already there.
//
// On Windows the rename fails while any process has the old file open, even
// just to read it, and a reader that polls the file has it open for a moment
// at a time. Such a failure passes by itself, so the rename is tried again
// for a short while. Elsewhere a rename never fails for that reason, and an
// error is returned at once. The same holds for a directory and the files
// in it.
func RenameReplacing(from, to string) error {
	deadline := time.Now().Add(renameRetryFor)
	for {
		err := os.Rename(from, to)
		if err == nil || errors.Is(err, fs.ErrNotExist) || runtime.GOOS != "windows" || time.Now().After(deadline) {
			return err
		}
		time.Sleep(renameRetryPause)
	}
}
