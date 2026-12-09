//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bhilton/remote-agent/internal/detach"
	"github.com/godbus/dbus/v5"
)

// The stand-ins of experiment D ("systemd selfscope"). The runner part
// plays a runner that asks systemd for a scope of its own before it starts
// its command. The agent part is the main process of a unit: it starts one
// runner the way the agent does and stays until it is told to stop.

// scopeLimit is how long a runner gives systemd to put it in its scope.
const scopeLimit = 5 * time.Second

// scopeRecord is what the runner part writes once it has asked for its
// scope and, unless it was told to exit, started its command.
type scopeRecord struct {
	scopeAttempt
	// Standin and Command are the runner and the command it started. The
	// command is zero when the runner exits after the request.
	Standin identity `json:"standin"`
	Command identity `json:"command"`
}

// selfScopeOptions is the command line of both parts.
type selfScopeOptions struct {
	// Bus is how the runner reaches systemd: one of scopeBuses.
	Bus string
	// Scope is the name of the scope unit the runner asks for.
	Scope string
	// Record is the file the runner writes its scopeRecord to.
	Record string
	// Exit makes the runner exit once it has written the record, without
	// starting a command.
	Exit bool
	// Once is a file the agent part creates when it starts the runner. An
	// agent that finds it starts none, so that the instance systemd starts
	// after a restart does not ask for the same scope again.
	Once string
}

func parseSelfScopeOptions(args []string) (selfScopeOptions, error) {
	var o selfScopeOptions
	flags := flag.NewFlagSet("selfscope", flag.ContinueOnError)
	flags.StringVar(&o.Bus, "bus", busSystem, "how to reach systemd: "+strings.Join(scopeBuses, ", "))
	flags.StringVar(&o.Scope, "scope", "", "name of the scope unit to ask for")
	flags.StringVar(&o.Record, "record", "", "file to write the record to")
	flags.BoolVar(&o.Exit, "exit", false, "exit after the request instead of starting a command")
	flags.StringVar(&o.Once, "once", "", "agent part: file that marks the runner as started")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if !slices.Contains(scopeBuses, o.Bus) {
		return o, fmt.Errorf("selfscope: unknown bus %q; there are %s", o.Bus, strings.Join(scopeBuses, ", "))
	}
	if o.Scope == "" || o.Record == "" {
		return o, errors.New("selfscope: -scope and -record are required")
	}
	return o, nil
}

// arguments is the command line of one part, which parseSelfScopeOptions
// reads back.
func (o selfScopeOptions) arguments(part string) []string {
	args := []string{"selfscope", part, "-bus", o.Bus, "-scope", o.Scope, "-record", o.Record}
	if o.Exit {
		args = append(args, "-exit")
	}
	if o.Once != "" {
		args = append(args, "-once", o.Once)
	}
	return args
}

// selfScope runs one part of the stand-in and returns its exit code.
func selfScope(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "selfscope: no part named")
		return 2
	}
	o, err := parseSelfScopeOptions(args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	switch args[0] {
	case "agent":
		if o.Once == "" {
			fmt.Fprintln(os.Stderr, "selfscope: agent: -once is required")
			return 2
		}
		return o.agent()
	case "runner":
		return o.runner()
	default:
		fmt.Fprintf(os.Stderr, "selfscope: unknown part %q\n", args[0])
		return 2
	}
}

// agent starts the runner in a session of its own, as the agent starts a
// runner (internal/detach), and then waits for the termination signal, on
// which it exits as the agent does.
func (o selfScopeOptions) agent() int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	marker, err := os.OpenFile(o.Once, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	switch {
	case err == nil:
		_ = marker.Close()
		if _, _, err := detach.Start(o.runnerCommand); err != nil {
			fmt.Fprintf(os.Stderr, "selfscope: agent: starting the runner: %v\n", err)
			return 1
		}
	case !errors.Is(err, fs.ErrExist):
		fmt.Fprintf(os.Stderr, "selfscope: agent: %v\n", err)
		return 1
	}
	<-stop
	return 0
}

func (o selfScopeOptions) runnerCommand() *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	cmd := exec.Command(self, o.arguments("runner")...)
	// What the runner prints goes to the journal of the unit.
	cmd.Stderr = os.Stderr
	return cmd
}

// runner asks for the scope, starts its command and waits for it. It
// ignores the termination signal as the real runner does: the signal is
// caught and dropped rather than set to be ignored, because an ignored
// signal stays ignored in the command it starts.
func (o selfScopeOptions) runner() int {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM)
	var record scopeRecord
	record.scopeAttempt = o.request()
	record.Standin, _ = identify(os.Getpid())
	if o.Exit {
		return o.write(record)
	}
	command := exec.Command("sleep", "3600")
	if err := command.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "selfscope: runner: starting the command: %v\n", err)
		o.write(record)
		return 1
	}
	record.Command, _ = identify(command.Process.Pid)
	if code := o.write(record); code != 0 {
		return code
	}
	_ = command.Wait()
	return 0
}

// request connects to systemd and asks for the scope. What it finds is
// the result; nothing here is a failure of the stand-in.
func (o selfScopeOptions) request() scopeAttempt {
	attempt := scopeAttempt{Bus: o.Bus, Scope: o.Scope, GroupBefore: cgroupOf(os.Getpid())}
	began := time.Now()
	conn, err := connectBus(o.Bus)
	attempt.Connect = time.Since(began)
	if err != nil {
		attempt.ErrorName, attempt.ErrorMessage = failureOf(err)
		return attempt
	}
	defer conn.Close()
	attempt.Connected = true
	began = time.Now()
	err = enterScope(conn, o.Scope, "runner stand-in of the systemd experiment (D)", scopeLimit)
	attempt.Request = time.Since(began)
	attempt.GroupAfter = cgroupOf(os.Getpid())
	if err != nil {
		attempt.ErrorName, attempt.ErrorMessage = failureOf(err)
		return attempt
	}
	attempt.Worked = true
	return attempt
}

// connectBus connects to systemd in the way the name says, and returns a
// connection that is ready for a request.
func connectBus(bus string) (*dbus.Conn, error) {
	switch bus {
	case busSystem:
		return dbus.ConnectSystemBus()
	case busPrivate:
		return dialManager("unix:path=/run/systemd/private")
	case busUser, busUserPrivate:
		// A program finds the user's bus through this variable, which a
		// login session sets and a system unit does not.
		runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
		if runtimeDir == "" {
			return nil, errors.New("XDG_RUNTIME_DIR is not set")
		}
		if bus == busUser {
			return dbus.Connect("unix:path=" + runtimeDir + "/bus")
		}
		return dialManager("unix:path=" + runtimeDir + "/systemd/private")
	default:
		return nil, fmt.Errorf("unknown bus %q", bus)
	}
}

// dialManager connects straight to a service manager's own socket. There is
// no bus daemon on the other end, so the connection is authenticated but
// sends no Hello, which only a bus daemon answers.
func dialManager(address string) (*dbus.Conn, error) {
	conn, err := dbus.Dial(address)
	if err != nil {
		return nil, err
	}
	if err := conn.Auth(nil); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// write writes the record, replacing the file by renaming so that the
// experiment never reads half of it, and returns the exit code that
// follows.
func (o selfScopeOptions) write(record scopeRecord) int {
	content, err := json.Marshal(record)
	if err == nil {
		temporary := o.Record + ".tmp"
		if err = os.WriteFile(temporary, content, 0o644); err == nil {
			err = os.Rename(temporary, o.Record)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfscope: runner: writing the record: %v\n", err)
		return 1
	}
	return 0
}

// readScopeRecord reads what a runner wrote.
func readScopeRecord(path string) (scopeRecord, error) {
	var record scopeRecord
	content, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	return record, json.Unmarshal(content, &record)
}
