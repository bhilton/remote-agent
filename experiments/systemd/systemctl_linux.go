//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// unitDir holds units until the next boot. Nothing the experiment installs
// is meant to outlast it, so it does not write to /etc.
const unitDir = "/run/systemd/system"

// command runs a program and returns what it printed. On a failure the
// error carries the output, which is where systemctl says what went wrong.
func command(name string, args ...string) (string, error) {
	output, err := exec.Command(name, args...).CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		return text, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, text)
	}
	return text, nil
}

// systemctl runs one systemctl command.
func systemctl(args ...string) error {
	_, err := command("systemctl", args...)
	return err
}

// unit is the name of a systemd unit, such as "example.service".
type unit string

// install writes the unit file and makes systemd read it.
func (u unit) install(content string) error {
	if err := os.WriteFile(filepath.Join(unitDir, string(u)), []byte(content), 0o644); err != nil {
		return err
	}
	return systemctl("daemon-reload")
}

// uninstall stops the unit and removes its file. It is for cleaning up, so
// it reports nothing: a unit that is already gone is as good.
func (u unit) uninstall() {
	_ = systemctl("stop", string(u))
	_ = systemctl("reset-failed", string(u))
	_ = os.Remove(filepath.Join(unitDir, string(u)))
	_ = systemctl("daemon-reload")
}

// properties returns the named properties of the unit.
func (u unit) properties(names ...string) (map[string]string, error) {
	args := []string{"show", string(u)}
	for _, name := range names {
		args = append(args, "--property="+name)
	}
	output, err := command("systemctl", args...)
	if err != nil {
		return nil, err
	}
	return parseProperties(output), nil
}

// state returns what systemd says about the unit now.
func (u unit) state() (unitState, error) {
	p, err := u.properties("ActiveState", "SubState", "Result", "MainPID")
	if err != nil {
		return unitState{}, err
	}
	state := unitState{Active: p["ActiveState"], Sub: p["SubState"], Result: p["Result"]}
	state.MainPID, _ = strconv.Atoi(p["MainPID"])
	return state, nil
}

// waitUntil waits until the unit's state satisfies done and returns it.
func (u unit) waitUntil(timeout time.Duration, done func(unitState) bool) (unitState, error) {
	var state unitState
	var err error
	ok := waitFor(timeout, func() bool {
		state, err = u.state()
		return err != nil || done(state)
	})
	if err != nil {
		return state, err
	}
	if !ok {
		return state, fmt.Errorf("%s is still %s after %s", u, state, timeout)
	}
	return state, nil
}

// killMain sends SIGKILL to the unit's main process and returns once
// systemd has finished with the unit.
func (u unit) killMain() error {
	if err := systemctl("kill", "--kill-whom=main", "--signal=SIGKILL", string(u)); err != nil {
		return err
	}
	// The command only sends the signal. What systemd then does with the
	// rest of the unit is the measurement, so wait for it: at most the time
	// a unit is given to stop, and some more.
	_, err := u.waitUntil(3*time.Minute, func(s unitState) bool { return !s.running() && s.settled() })
	return err
}

// journal returns what the journal holds for the unit since a moment, as
// plain lines. It is kept beside the report to explain a result.
func (u unit) journal(since time.Time) string {
	// The journal writes in batches; without this the last lines can be
	// missing.
	_, _ = command("journalctl", "--sync")
	// To the microsecond: rows follow each other within a second, and a
	// time in whole seconds would repeat the end of the row before.
	output, err := command("journalctl", "--unit="+string(u), "--no-pager", "--output=short-monotonic",
		fmt.Sprintf("--since=@%d.%06d", since.Unix(), since.Nanosecond()/1000))
	if err != nil {
		return err.Error()
	}
	return output
}

// requireSystemd refuses to run where the measurements would mean nothing.
func requireSystemd() error {
	if os.Geteuid() != 0 {
		return errors.New("must run as root: it installs and controls system units")
	}
	if name := programOf(1); name != "systemd" {
		return fmt.Errorf("process 1 is %q, not systemd", name)
	}
	if _, err := os.Stat(unitDir); err != nil {
		return fmt.Errorf("no place for runtime units: %w", err)
	}
	return nil
}
