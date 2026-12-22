package process

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bhilton/remote-agent/internal/fileio"
	"github.com/bhilton/remote-agent/internal/state"
)

// ErrNotFound means there is no process with the given ID.
var ErrNotFound = errors.New("no such process")

// Dir is the directory of one process, as an absolute path.
type Dir string

func (d Dir) file(name string) string {
	return filepath.Join(string(d), name)
}

// RunnerLogFile is where the runner's own messages go.
func (d Dir) RunnerLogFile() string { return d.file("runner.log") }

// StdoutFile is where the stdout of the command is captured.
func (d Dir) StdoutFile() string { return d.file("stdout.log") }

// StderrFile is where the stderr of the command is captured.
func (d Dir) StderrFile() string { return d.file("stderr.log") }

// ScriptFile is the path of the script file named in a request record.
func (d Dir) ScriptFile(name string) string { return d.file(name) }

func (d Dir) requestFile() string { return d.file("request.json") }
func (d Dir) runnerFile() string  { return d.file("runner.ndjson") }
func (d Dir) verdictFile() string { return d.file("verdict.json") }
func (d Dir) lockFile() string    { return d.file("runner.lock") }

// stopFile is in a directory of its own, which holds what the agent asks
// the runner to do, one file for each request.
func (d Dir) stopFile() string { return filepath.Join(string(d), "control", "stop.json") }

// WriteVerdict writes verdict.json.
func (d Dir) WriteVerdict(verdict Verdict) error {
	verdict.Format = formatVersion
	return writeRecord(d.verdictFile(), verdict)
}

// HasVerdict reports whether an agent has given the process an outcome.
func (d Dir) HasVerdict() bool {
	_, err := os.Stat(d.verdictFile())
	return err == nil
}

// VerdictAbsent confirms that a runner can rule out an earlier verdict.
// Even a dangling link must block execution when recovering cgroup work.
func (d Dir) VerdictAbsent() (bool, error) {
	_, err := os.Lstat(d.verdictFile())
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// RequestStop asks the runner to stop the process, by writing
// control/stop.json. A request that is already there stands, so that the
// time of the first one is kept. Looking and writing are two steps: callers
// that can run at the same moment must take turns, as the tracker does.
func (d Dir) RequestStop(at time.Time) error {
	if d.StopRequested() {
		return nil
	}
	// Create only the control directory. A stop that races withdrawal
	// must not recreate the process directory under its published name.
	path := d.stopFile()
	err := os.Mkdir(filepath.Dir(path), state.DirMode)
	if err == nil || errors.Is(err, fs.ErrExist) {
		err = writeRecord(path, StopRequest{Format: formatVersion, Time: at})
	}
	return d.recordError(err)
}

// A missing file can mean damage to a retained process. Only a missing
// directory makes the process unknown, including after withdrawal.
func (d Dir) recordError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		if _, statErr := os.Lstat(string(d)); errors.Is(statErr, fs.ErrNotExist) {
			return ErrNotFound
		}
	}
	return err
}

// StopRequested reports whether the runner has been asked to stop the
// process. The runner asks this often, so it only looks whether the file is
// there: the file gets its name once its content is complete.
func (d Dir) StopRequested() bool {
	_, err := os.Stat(d.stopFile())
	return err == nil
}

// StopRequest returns the request to stop the process, or nil when no stop
// was asked for.
func (d Dir) StopRequest() (*StopRequest, error) {
	var request StopRequest
	if err := readRecord(fileio.ReadFile, d.stopFile(), &request, &request.Format); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &request, nil
}

// readVerdict returns nil when there is no verdict.
func (d Dir) readVerdict() (*Verdict, error) {
	var verdict Verdict
	if err := readRecord(readOutcomeFile, d.verdictFile(), &verdict, &verdict.Format); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &verdict, nil
}

// readEvents returns the events the runner has recorded so far.
func (d Dir) readEvents() ([]Event, error) {
	data, err := readOutcomeFile(d.runnerFile())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var events []Event
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		var event Event
		// A line that does not parse is one the runner is still writing, or
		// was writing when the machine went down. Every complete line
		// before it stands.
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		if event.Format != formatVersion {
			return nil, fmt.Errorf("%s: record format %d is not supported", d.runnerFile(), event.Format)
		}
		events = append(events, event)
	}
	return events, nil
}

// readRecord reads one JSON record. format points at the field of record
// that receives the record's format version.
func readRecord(read func(string) ([]byte, error), path string, record any, format *int) error {
	data, err := read(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, record); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if *format != formatVersion {
		return fmt.Errorf("%s: record format %d is not supported", path, *format)
	}
	return nil
}

func writeRecord(path string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return state.WriteFileDurable(path, append(data, '\n'))
}

// Finished reports whether the process has an outcome. It reads less than
// Load does, for a caller that asks often.
func (d Dir) Finished() (bool, error) {
	events, err := d.readEvents()
	if err != nil {
		return false, err
	}
	for _, event := range events {
		if event.Event == eventFinished {
			return true, nil
		}
	}
	verdict, err := d.readVerdict()
	return verdict != nil, err
}
