//go:build linux

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/bhilton/remote-agent/internal/detach"
)

// The stand-in plays the agent in the handover experiment. It does what
// ADR 0013 asks of an agent during an update and nothing else: it serves on
// a fixed port, and when told to it starts a successor, stops serving,
// waits for the successor to serve and exits. Like the agent it fails at
// once when the port is taken, and it ends in an orderly way on the
// termination signal.
//
// Every instance writes what happens to it as a line of a file that all
// instances share. The experiment reads that file; it is the only way to
// learn what happened to a process that systemd has since ended.

const (
	// eventsFile is the shared file, in the directory of the experiment.
	eventsFile = "events.ndjson"
	// handoverFile is created by the experiment to ask the serving
	// instance to hand over. The instance that removes it is the one that
	// acts, so one file causes one handover.
	handoverFile = "handover"
)

// Events an instance records.
const (
	eventStarted         = "started"
	eventBindFailed      = "bind_failed"
	eventServing         = "serving"
	eventStopRequested   = "stop_requested"
	eventHandedOver      = "handed_over"
	eventSuccessorSilent = "successor_silent"
)

// standinEvent is one line of the events file.
type standinEvent struct {
	Event string `json:"event"`
	// Generation is 1 for an instance that systemd started and one more
	// for each handover.
	Generation int    `json:"generation"`
	PID        int    `json:"pid"`
	StartTime  uint64 `json:"start_time"`
	// Group is the control group the instance found itself in.
	Group string `json:"cgroup"`
}

// instance returns the process the event is about.
func (e standinEvent) instance() identity {
	return identity{PID: e.PID, StartTime: e.StartTime}
}

// standinOptions is the command line of one instance.
type standinOptions struct {
	// Dir holds the events file and the handover file.
	Dir        string
	Port       int
	Generation int
	// Notify makes the instance tell systemd when it serves, as a unit
	// with Type=notify expects, and name its successor as the new main
	// process before it exits.
	Notify bool
	// PIDFile, when set, is where an instance writes its process ID once
	// it serves, for a unit with Type=forking.
	PIDFile string
	// SuccessorScope starts the successor in a transient scope unit of its
	// own, outside the control group of the unit.
	SuccessorScope bool
	// Reparent starts the successor through a process that exits at once.
	// The successor then has systemd for its parent before the old
	// instance names it as the main process.
	Reparent bool
}

// parseStandinOptions reads the flags that arguments builds.
func parseStandinOptions(args []string) (standinOptions, error) {
	var o standinOptions
	flags := flag.NewFlagSet("standin", flag.ContinueOnError)
	flags.StringVar(&o.Dir, "dir", "", "directory of the experiment")
	flags.IntVar(&o.Port, "port", 0, "port to serve on")
	flags.IntVar(&o.Generation, "generation", 1, "1, and one more for each handover")
	flags.BoolVar(&o.Notify, "notify", false, "notify systemd")
	flags.StringVar(&o.PIDFile, "pidfile", "", "file to write the process ID to")
	flags.BoolVar(&o.SuccessorScope, "successor-scope", false, "start the successor in a scope of its own")
	flags.BoolVar(&o.Reparent, "reparent", false, "start the successor through a process that exits at once")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if o.Dir == "" || o.Port == 0 {
		return o, errors.New("standin: -dir and -port are required")
	}
	return o, nil
}

// arguments is the command line that parseStandinOptions reads back.
func (o standinOptions) arguments(mode string) []string {
	args := []string{
		"standin", mode,
		"-dir", o.Dir,
		"-port", strconv.Itoa(o.Port),
		"-generation", strconv.Itoa(o.Generation),
	}
	if o.Notify {
		args = append(args, "-notify")
	}
	if o.PIDFile != "" {
		args = append(args, "-pidfile", o.PIDFile)
	}
	if o.SuccessorScope {
		args = append(args, "-successor-scope")
	}
	if o.Reparent {
		args = append(args, "-reparent")
	}
	return args
}

// standin runs one of the stand-in's parts and returns its exit code.
func standin(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "standin: no part named")
		return 2
	}
	o, err := parseStandinOptions(args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	switch args[0] {
	case "serve":
		return o.serve()
	case "launch":
		return o.launch()
	case "spawn":
		return o.spawn()
	default:
		fmt.Fprintf(os.Stderr, "standin: unknown part %q\n", args[0])
		return 2
	}
}

// serve is the life of one instance.
func (o standinOptions) serve() int {
	// The signal is caught before anything is recorded, so that an
	// instance that systemd ends right after it started still says so.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	o.record(eventStarted)

	listener, err := o.bind()
	if err != nil {
		o.record(eventBindFailed)
		fmt.Fprintf(os.Stderr, "standin: generation %d: %v\n", o.Generation, err)
		return 1
	}
	go o.answer(listener)
	if err := o.announce(); err != nil {
		fmt.Fprintf(os.Stderr, "standin: generation %d: %v\n", o.Generation, err)
		return 1
	}
	o.record(eventServing)

	trigger := filepath.Join(o.Dir, handoverFile)
	for {
		select {
		case <-stop:
			o.record(eventStopRequested)
			return 0
		case <-time.After(pollInterval):
			if os.Remove(trigger) == nil {
				return o.handOver(listener)
			}
		}
	}
}

// bind takes the port. An instance that systemd started tries once, as the
// agent does. A successor tries for a while, because the instance before it
// gives the port up only after it has started the successor.
func (o standinOptions) bind() (net.Listener, error) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(o.Port))
	listener, err := net.Listen("tcp", address)
	if err == nil || o.Generation == 1 {
		return listener, err
	}
	waitFor(5*time.Second, func() bool {
		listener, err = net.Listen("tcp", address)
		return err == nil
	})
	return listener, err
}

// answer tells whoever connects which instance holds the port.
func (o standinOptions) answer(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		fmt.Fprintf(connection, "%d\n", os.Getpid())
		_ = connection.Close()
	}
}

// announce tells systemd, in the way the unit expects, that this instance
// serves.
func (o standinOptions) announce() error {
	if o.PIDFile != "" {
		if err := writePIDFile(o.PIDFile); err != nil {
			return err
		}
	}
	// Only the instance that systemd started reports readiness itself. A
	// successor is announced by the instance it replaces, which is the
	// only process a unit with the default NotifyAccess=main listens to.
	if o.Notify && o.Generation == 1 {
		return notifySystemd("READY=1")
	}
	return nil
}

// handOver is the update of ADR 0013 from the side of the old agent: start
// the successor, stop serving, wait until the successor serves, exit.
func (o standinOptions) handOver(listener net.Listener) int {
	next := o
	next.Generation++
	if err := next.start(); err != nil {
		fmt.Fprintf(os.Stderr, "standin: starting the successor: %v\n", err)
		return 3
	}
	_ = listener.Close()
	successor, ok := waitForEvent(o.Dir, eventServing, next.Generation, 15*time.Second)
	if !ok {
		o.record(eventSuccessorSilent)
		return 3
	}
	if o.Notify {
		if err := notifySystemd("MAINPID=" + strconv.Itoa(successor.PID)); err != nil {
			fmt.Fprintf(os.Stderr, "standin: naming the successor to systemd: %v\n", err)
		}
		// systemd finds out who sent a notification by looking at the
		// sender, which it cannot do once the sender is gone. A program
		// that does this for real waits for systemd to confirm; a pause is
		// enough to show what systemd does with the message.
		time.Sleep(500 * time.Millisecond)
	}
	o.record(eventHandedOver)
	return 0
}

// start starts this instance from the instance before it: directly, or
// through a process that only starts it and exits. In the second case the
// instance is an orphan by the time start returns, and the kernel has
// given it process 1 for a parent.
func (o standinOptions) start() error {
	if !o.Reparent {
		_, _, err := detach.Start(o.command)
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	intermediate := exec.Command(self, o.arguments("spawn")...)
	intermediate.Stderr = os.Stderr
	return intermediate.Run()
}

// spawn is the process in between: it starts the instance and exits.
func (o standinOptions) spawn() int {
	if _, _, err := detach.Start(o.command); err != nil {
		fmt.Fprintf(os.Stderr, "standin: spawn: %v\n", err)
		return 1
	}
	return 0
}

// command builds the command line of this instance, to be started by the
// instance before it. A successor is started the way the agent starts a
// runner: in a session of its own and with nothing else done to separate
// it, unless the experiment asks for a scope.
func (o standinOptions) command() *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	args := o.arguments("serve")
	program := self
	if o.SuccessorScope {
		// systemd-run asks for a scope that holds itself and then turns
		// into the program, so the instance is in the scope from its
		// first moment.
		scope := fmt.Sprintf("--unit=%s%d.scope", successorScopePrefix, o.Generation)
		args = append([]string{"--scope", "--quiet", "--collect", scope, "--", self}, args...)
		program = "systemd-run"
	}
	cmd := exec.Command(program, args...)
	// What an instance prints goes to the journal of the unit.
	cmd.Stderr = os.Stderr
	return cmd
}

// successorScopePrefix starts the name of every scope a successor is put
// in, so that the experiment can find and stop them.
const successorScopePrefix = "remote-agent-experiment-successor-generation-"

// launch is the start command of a unit with Type=forking: it starts the
// instance that serves and exits once that instance has written its PID
// file, which is when systemd reads it.
func (o standinOptions) launch() int {
	if _, _, err := detach.Start(o.command); err != nil {
		fmt.Fprintf(os.Stderr, "standin: launch: %v\n", err)
		return 1
	}
	if _, ok := waitForEvent(o.Dir, eventServing, o.Generation, 15*time.Second); !ok {
		fmt.Fprintln(os.Stderr, "standin: launch: the instance did not serve")
		return 1
	}
	return 0
}

// record appends one event about this instance to the shared file. Each
// event is one short write to a file opened for appending, so the lines of
// several instances do not mix.
func (o standinOptions) record(event string) {
	self, _ := identify(os.Getpid())
	line, err := json.Marshal(standinEvent{
		Event: event, Generation: o.Generation,
		PID: self.PID, StartTime: self.StartTime, Group: cgroupOf(self.PID),
	})
	if err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(o.Dir, eventsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "standin: recording %s: %v\n", event, err)
		return
	}
	defer file.Close()
	_, _ = file.Write(append(line, '\n'))
}

// readEvents returns every event recorded so far.
func readEvents(dir string) []standinEvent {
	file, err := os.Open(filepath.Join(dir, eventsFile))
	if err != nil {
		return nil
	}
	defer file.Close()
	var events []standinEvent
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var event standinEvent
		if json.Unmarshal(scanner.Bytes(), &event) == nil {
			events = append(events, event)
		}
	}
	return events
}

// waitForEvent waits for the first event of one kind from an instance of
// one generation.
func waitForEvent(dir, kind string, generation int, timeout time.Duration) (standinEvent, bool) {
	var found standinEvent
	ok := waitFor(timeout, func() bool {
		for _, event := range readEvents(dir) {
			if event.Event == kind && event.Generation == generation {
				found = event
				return true
			}
		}
		return false
	})
	return found, ok
}

// writePIDFile writes the ID of this process to path. The file is replaced
// by renaming, so systemd never reads half a number.
func writePIDFile(path string) error {
	temporary := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := os.WriteFile(temporary, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// notifySystemd sends one message to the service manager, over the socket
// it names in the environment of a unit's processes (sd_notify).
func notifySystemd(message string) error {
	name := os.Getenv("NOTIFY_SOCKET")
	if name == "" {
		return errors.New("NOTIFY_SOCKET is not set; the unit does not take notifications")
	}
	connection, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: name, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer connection.Close()
	_, err = connection.Write([]byte(message))
	return err
}
