//go:build linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// handoverUnit is the unit that runs the stand-in.
	handoverUnit = unit("remote-agent-experiment-handover.service")
	// handoverPIDFile is the PID file of the Type=forking variant. systemd
	// wants it under /run.
	handoverPIDFile = "/run/remote-agent-experiment-handover.pid"
)

// handoverVariant is one kind of unit the handover is tried under.
type handoverVariant struct {
	Name     string
	Settings []string
	// Forking starts the stand-in through its launch part, which exits
	// once the serving instance runs.
	Forking bool
	// Options are those of the stand-in that depend on the variant.
	Options standinOptions
}

var handoverVariants = []handoverVariant{
	{
		Name:     "`Type=simple`, `Restart=always`",
		Settings: []string{"Restart=always"},
	},
	{
		Name: "`Type=simple`, `Restart=no`",
	},
	{
		Name:     "`Type=simple`, `Restart=always`, `KillMode=process`",
		Settings: []string{"Restart=always", "KillMode=process"},
	},
	{
		Name:     "`Type=simple`, `Restart=no`, `KillMode=process`",
		Settings: []string{"KillMode=process"},
	},
	{
		Name:     "`Type=simple`, `Restart=always`, successor started in a scope",
		Settings: []string{"Restart=always"},
		Options:  standinOptions{SuccessorScope: true},
	},
	{
		Name:     "`Type=notify`, `Restart=always`, the old instance sends `MAINPID=`",
		Settings: []string{"Type=notify", "Restart=always"},
		Options:  standinOptions{Notify: true},
	},
	{
		Name:     "`Type=notify`, `Restart=always`, as above, and the successor is started through a process that exits",
		Settings: []string{"Type=notify", "Restart=always"},
		Options:  standinOptions{Notify: true, Reparent: true},
	},
	{
		Name:     "`Type=forking`, `PIDFile=`, `Restart=always`, the successor rewrites the file",
		Settings: []string{"Type=forking", "PIDFile=" + handoverPIDFile, "Restart=always"},
		Forking:  true,
		Options:  standinOptions{PIDFile: handoverPIDFile},
	},
}

// handoverExperiment is experiment B.
type handoverExperiment struct {
	// self is this program, which the unit runs as the stand-in.
	self string
	// dir is the directory the instances share, and logs is where the
	// journal and the events of each row are kept.
	dir, logs string
	progress  io.Writer
}

// run measures every variant. An error names a row that was not valid.
func (e *handoverExperiment) run() ([]handoverResult, []error) {
	var results []handoverResult
	var problems []error
	defer handoverUnit.uninstall()
	for _, variant := range handoverVariants {
		name := "handover: " + variant.Name
		fmt.Fprintf(e.progress, "%s\n", name)
		result, err := e.row(variant)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", name, err))
			continue
		}
		results = append(results, result)
	}
	return results, problems
}

// row takes one measurement: the stand-in under one unit, one handover,
// and what systemd made of it once nothing changed any more.
func (e *handoverExperiment) row(variant handoverVariant) (result handoverResult, err error) {
	began := time.Now()
	if err := os.RemoveAll(e.dir); err != nil {
		return result, err
	}
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		return result, err
	}
	_ = os.Remove(handoverPIDFile)
	defer e.cleanUp(began, variant)

	options := variant.Options
	options.Dir, options.Generation = e.dir, 1
	if options.Port, err = freePort(); err != nil {
		return result, err
	}
	old, err := e.startUnit(variant, options)
	if err != nil {
		return result, err
	}

	// Ask for the handover and wait until the old instance says that its
	// successor serves, which is the last thing it does before it exits.
	if err := os.WriteFile(filepath.Join(e.dir, handoverFile), nil, 0o644); err != nil {
		return result, err
	}
	if _, ok := waitForEvent(e.dir, eventHandedOver, 1, 30*time.Second); !ok {
		return result, errors.New("the old instance did not hand over")
	}
	successor, ok := waitForEvent(e.dir, eventServing, 2, time.Second)
	if !ok {
		return result, errors.New("the successor did not record that it serves")
	}

	state, err := e.settle()
	if err != nil {
		return result, err
	}
	events := readEvents(e.dir)
	later := startedAfterwards(events, old, successor)
	result = handoverResult{
		Variant:           variant.Name,
		Successor:         fateOf(successor.instance(), events),
		StartedAfterwards: len(later),
		Serving:           e.servedBy(options.Port, successor, later),
		Unit:              state.String(),
		MainProcess:       mainProcess(state, old, successor, later),
		OldGroup:          old.Group,
		SuccessorGroup:    successor.Group,
	}
	result.AfterStop, err = e.stopUnit(old, successor, later)
	return result, err
}

// stopUnit stops the unit and says what that did to each instance that
// was running. An instance that keeps running is outside what systemd
// supervises, and one that is killed got no chance to end in an orderly
// way.
func (e *handoverExperiment) stopUnit(old, successor standinEvent, later []identity) (string, error) {
	running := living(readEvents(e.dir))
	if err := systemctl("stop", string(handoverUnit)); err != nil {
		return "", err
	}
	// An instance that was asked to stop records that and exits at once.
	time.Sleep(time.Second)
	events := readEvents(e.dir)
	var fates []string
	for _, instance := range running {
		fates = append(fates, whichInstance(instance.PID, old, successor, later)+": "+fateOf(instance, events))
	}
	if len(fates) == 0 {
		return "nothing was running", nil
	}
	return strings.Join(fates, "; "), nil
}

// startUnit installs and starts the unit and returns the instance that
// serves, once systemd takes that instance for the main process.
func (e *handoverExperiment) startUnit(variant handoverVariant, options standinOptions) (standinEvent, error) {
	part := "serve"
	if variant.Forking {
		part = "launch"
	}
	text, err := unitFile("stand-in for an agent that hands over (experiment B)",
		append([]string{e.self}, options.arguments(part)...), variant.Settings)
	if err != nil {
		return standinEvent{}, err
	}
	if err := handoverUnit.install(text); err != nil {
		return standinEvent{}, err
	}
	if err := systemctl("start", string(handoverUnit)); err != nil {
		return standinEvent{}, err
	}
	old, ok := waitForEvent(e.dir, eventServing, 1, 15*time.Second)
	if !ok {
		return old, errors.New("the stand-in did not serve")
	}
	state, err := handoverUnit.waitUntil(10*time.Second, func(s unitState) bool { return s.MainPID == old.PID })
	if err != nil {
		return old, fmt.Errorf("systemd does not take the serving instance %d for the main process: %w", old.PID, err)
	}
	if !state.running() {
		return old, fmt.Errorf("the unit is %s before the handover", state)
	}
	return old, nil
}

// settle waits until the unit and the set of running instances have stayed
// the same for a while, and returns the state of the unit. A unit that
// systemd restarts in a loop settles when systemd gives up.
func (e *handoverExperiment) settle() (unitState, error) {
	const quiet, limit = 5 * time.Second, 90 * time.Second
	began := time.Now()
	var last string
	unchangedSince := began
	for {
		state, err := handoverUnit.state()
		if err != nil {
			return state, err
		}
		events := readEvents(e.dir)
		picture := fmt.Sprint(state, len(events), living(events))
		if picture != last {
			last, unchangedSince = picture, time.Now()
		}
		if state.settled() && time.Since(unchangedSince) >= quiet {
			return state, nil
		}
		if time.Since(began) > limit {
			return state, fmt.Errorf("nothing settled within %s; the unit is %s", limit, state)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// living returns the instances that still run.
func living(events []standinEvent) []identity {
	var running []identity
	for _, event := range events {
		if event.Event == eventStarted && event.instance().alive() {
			running = append(running, event.instance())
		}
	}
	return running
}

// startedAfterwards returns the instances that are neither the old one nor
// its successor: those that systemd started once the old one had exited.
func startedAfterwards(events []standinEvent, old, successor standinEvent) []identity {
	var later []identity
	for _, event := range events {
		instance := event.instance()
		if event.Event == eventStarted && instance != old.instance() && instance != successor.instance() {
			later = append(later, instance)
		}
	}
	return later
}

// fateOf says what became of an instance. One that is gone and never
// recorded the termination signal was ended by a signal it could not
// catch.
func fateOf(instance identity, events []standinEvent) string {
	if instance.alive() {
		return "keeps running"
	}
	for _, event := range events {
		if event.Event == eventStopRequested && event.instance() == instance {
			return "ended on `SIGTERM`"
		}
	}
	return "killed, no orderly stop"
}

// servedBy asks the port which instance holds it.
func (e *handoverExperiment) servedBy(port int, successor standinEvent, later []identity) string {
	connection, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return "nobody"
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	line, err := bufio.NewReader(connection).ReadString('\n')
	if err != nil {
		return "nobody"
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(line))
	return whichInstance(pid, standinEvent{}, successor, later)
}

// mainProcess says which instance systemd takes for the main process of
// the unit.
func mainProcess(state unitState, old, successor standinEvent, later []identity) string {
	if state.MainPID == 0 {
		return "none"
	}
	return whichInstance(state.MainPID, old, successor, later)
}

// whichInstance names the instance with a process ID in the words of the
// report.
func whichInstance(pid int, old, successor standinEvent, later []identity) string {
	switch {
	case pid == successor.PID:
		return "the successor"
	case pid != 0 && pid == old.PID:
		return "the old instance"
	case slices.ContainsFunc(later, func(instance identity) bool { return instance.PID == pid }):
		return "an instance that systemd started afterwards"
	default:
		return fmt.Sprintf("process %d, which is no instance", pid)
	}
}

// cleanUp ends everything a row left and keeps its journal and events.
func (e *handoverExperiment) cleanUp(since time.Time, variant handoverVariant) {
	events := readEvents(e.dir)
	for _, event := range events {
		if event.Event == eventStarted {
			event.instance().kill()
		}
	}
	_ = systemctl("stop", string(handoverUnit))
	_ = systemctl("stop", successorScopePrefix+"*.scope")
	_ = systemctl("reset-failed", string(handoverUnit))
	_ = os.Remove(handoverPIDFile)

	var recorded strings.Builder
	for _, event := range events {
		fmt.Fprintf(&recorded, "%s generation=%d pid=%d cgroup=%s\n", event.Event, event.Generation, event.PID, event.Group)
	}
	log := filepath.Join(e.logs, "handover.log")
	appendLog(log, variant.Name+" / events", recorded.String())
	appendLog(log, variant.Name+" / journal", handoverUnit.journal(since))
}

// freePort returns a port of the loopback address that was free a moment
// ago. Every instance of one row has to use the same port, so it cannot be
// left to each instance to ask for one.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}
