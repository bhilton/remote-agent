// Command executor writes and verifies one local workload, reporting events
// as it runs so a framework can observe it independently.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const chunkSize = 1 << 20

type workload struct {
	attempt string
	size    int
	seconds int
}

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	flags := flag.NewFlagSet("executor", flag.ContinueOnError)
	input := flags.String("workload", "", "workload JSON path")
	output := flags.String("output-dir", "", "fresh output directory")
	if err := flags.Parse(args); err != nil {
		return 2, err
	}
	if *input == "" || *output == "" || flags.NArg() != 0 {
		return 2, errors.New("usage: executor --workload FILE --output-dir DIR")
	}
	f, err := os.Open(*input)
	if err != nil {
		return 2, err
	}
	var w workload
	err = w.parse(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return 2, err
	}
	// Claim the directory before creating any evidence. A previous attempt
	// must never contribute records or an artifact to this one.
	if err := os.Mkdir(*output, 0700); err != nil {
		return 2, err
	}
	events, err := os.OpenFile(filepath.Join(*output, "events.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 2, err
	}
	code, err := execute(w, *output, events, time.Now)
	if closeErr := events.Close(); closeErr != nil {
		return 2, errors.Join(err, closeErr)
	}
	return code, err
}

func (w *workload) parse(input io.Reader) error {
	// Decode each exact key once. Struct decoding accepts case variants and
	// silently replaces duplicate values, which can disagree with the reader.
	fields := map[string]any{"attempt_id": &w.attempt, "bytes_to_write": &w.size, "operation_timeout_seconds": &w.seconds}
	// Read one byte beyond the limit so a valid prefix cannot hide excess input.
	limited := &io.LimitedReader{R: input, N: (1 << 20) + 1}
	d := json.NewDecoder(limited)
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return errors.New("expected a workload object")
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		name := key.(string)
		field, ok := fields[name]
		if !ok {
			return fmt.Errorf("unknown or duplicate field %q", name)
		}
		if err := d.Decode(field); err != nil {
			return err
		}
		delete(fields, name)
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing workload data")
	}
	if limited.N == 0 {
		return errors.New("workload exceeds 1 MiB")
	}
	if len(fields) != 0 ||
		!regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString(w.attempt) ||
		w.size < 1 || w.size > 8*chunkSize || w.seconds < 1 || w.seconds > 300 {
		return errors.New("missing or invalid workload fields")
	}
	return nil
}

type payload struct {
	Operation string `json:"operation,omitempty"`
	Completed int    `json:"completed_bytes,omitempty"`
	Total     int    `json:"total_bytes,omitempty"`
	Status    string `json:"status,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Name      string `json:"name,omitempty"`
}

func execute(w workload, dir string, out io.Writer, now func() time.Time) (int, error) {
	// Encode writes each complete LF-terminated line directly to the file.
	// At most eight progress events and seven other small, fixed records fit
	// comfortably within the example's line and stream limits.
	enc := json.NewEncoder(out)
	sequence := 0
	var eventErr error
	emit := func(kind string, p payload) {
		if eventErr != nil {
			return
		}
		sequence++
		eventErr = enc.Encode(struct {
			Version  int     `json:"version"`
			Attempt  string  `json:"attempt_id"`
			Sequence int     `json:"sequence"`
			Type     string  `json:"type"`
			Payload  payload `json:"payload"`
		}{1, w.attempt, sequence, kind, p})
	}
	artifacts := filepath.Join(dir, "artifacts")
	path := filepath.Join(artifacts, "data.bin")
	for _, op := range []string{"write", "verify"} {
		deadline := now().Add(time.Duration(w.seconds) * time.Second)
		expired := func() bool { return !now().Before(deadline) }
		emit("operation_started", payload{Operation: op})
		if eventErr != nil {
			return 2, eventErr
		}
		var err error
		var sum string
		if op == "write" {
			err = writeData(path, w.size, expired, func(n int) error {
				emit("progress", payload{Operation: op, Completed: n, Total: w.size})
				return eventErr
			})
		} else {
			sum, err = verify(path, w.size, expired)
		}
		// Close can itself block. Decide the outcome only after it returns.
		status := "passed"
		if expired() || errors.Is(err, os.ErrDeadlineExceeded) {
			status = "timed_out"
			err = os.ErrDeadlineExceeded
		} else if err != nil {
			status = "failed"
		} else if op == "verify" {
			emit("measurement", payload{Bytes: w.size, SHA256: sum})
			emit("artifact", payload{Name: "data.bin"})
		}
		emit("operation_finished", payload{Operation: op, Status: status})
		if err != nil || op == "verify" {
			emit("workload_finished", payload{Status: status})
		}
		if eventErr != nil {
			return 2, eventErr
		}
		if err != nil {
			return 1, fmt.Errorf("%s: %w", op, err)
		}
	}
	return 0, nil
}

func writeData(path string, size int, expired func() bool, progress func(int) error) (err error) {
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	// A full chunk is a multiple of the 256-byte pattern.
	buf := make([]byte, min(size, chunkSize))
	for i := range buf {
		buf[i] = byte(i)
	}
	for offset := 0; offset < size; {
		if expired() {
			return os.ErrDeadlineExceeded
		}
		n := min(len(buf), size-offset)
		if _, err := f.Write(buf[:n]); err != nil {
			return err
		}
		offset += n
		if err := progress(offset); err != nil {
			return err
		}
		if offset < size && !expired() {
			time.Sleep(200 * time.Millisecond)
		}
	}
	return nil
}

func verify(path string, size int, expired func() bool) (sum string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	hash := sha256.New()
	buf := make([]byte, min(size, chunkSize))
	for offset := 0; offset < size; {
		if expired() {
			return "", os.ErrDeadlineExceeded
		}
		chunk := buf[:min(len(buf), size-offset)]
		if _, err := io.ReadFull(f, chunk); err != nil {
			return "", err
		}
		for i, b := range chunk {
			if b != byte(offset+i) {
				return "", fmt.Errorf("unexpected byte at offset %d", offset+i)
			}
		}
		hash.Write(chunk)
		offset += len(chunk)
	}
	if _, err := f.Read(buf[:1]); err != io.EOF {
		if err == nil {
			err = errors.New("artifact longer than requested")
		}
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
