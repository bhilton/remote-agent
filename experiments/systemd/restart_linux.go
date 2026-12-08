//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bhilton/remote-agent/client"
)

const (
	// restartUnit is the unit that runs the real agent.
	restartUnit = unit("remote-agent-experiment.service")
	// runnerScope is the scope a runner and its command are moved to. A
	// row has one tracked process and removes the scope when it ends, so
	// one name serves every row.
	runnerScope = unit("remote-agent-experiment-runner.scope")
)

// restartConfig is one kind of unit the restart experiment runs under.
type restartConfig struct {
	// Name is how the report calls the unit.
	Name string
	// Settings are lines for the [Service] section.
	Settings []string
	// KillMode is what systemd must report for the unit, so that a line
	// in Settings that systemd did not take cannot pass for a result.
	KillMode string
	// Scope moves the runner and its command into a transient scope unit
	// before the action.
	Scope bool
}

var restartConfigs = []restartConfig{
	{Name: "default settings", KillMode: "control-group"},
	{Name: "`KillMode=process`", Settings: []string{"KillMode=process"}, KillMode: "process"},
	{Name: "`KillMode=mixed`", Settings: []string{"KillMode=mixed"}, KillMode: "mixed"},
	{Name: "default settings, runner moved to a scope", KillMode: "control-group", Scope: true},
}

// restartAction is something done to the unit while a process is tracked.
type restartAction struct {
	Name string
	// do carries the action out and returns once systemd has finished with
	// it. The unit may be stopped then.
	do func() error
}

var restartActions = []restartAction{
	{Name: "`systemctl restart`", do: func() error {
		return systemctl("restart", string(restartUnit))
	}},
	{Name: "`systemctl stop`, then `start`", do: func() error {
		// The experiment starts every unit again that an action left
		// stopped, so only the stop is here.
		return systemctl("stop", string(restartUnit))
	}},
	{Name: "`SIGKILL` to the main process", do: func() error {
		if err := systemctl("kill", "--kill-whom=main", "--signal=SIGKILL", string(restartUnit)); err != nil {
			return err
		}
		// The command only sends the signal. What systemd then does with
		// the rest of the unit is the measurement, so wait for it: at most
		// the time a unit is given to stop, and some more.
		_, err := restartUnit.waitUntil(3*time.Minute, func(s unitState) bool { return !s.running() && s.settled() })
		return err
	}},
}

// trackedCommand is a command the agent is asked to run.
type trackedCommand struct {
	Name    string
	Request client.StartRequest
	// IgnoresTerm says whether the command must be found ignoring the
	// termination signal before the action.
	IgnoresTerm bool
}

// Both commands sleep for an hour, far longer than the experiment runs.
// systemd stops a unit by sending the termination signal first, and what
// follows depends on whether the command ends on it, so both kinds are
// measured.
var trackedCommands = []trackedCommand{
	{
		Name:    "ends on `SIGTERM`",
		Request: client.StartRequest{Argv: []string{"sleep", "3600"}},
	},
	{
		Name: "ignores `SIGTERM`",
		// A signal that the shell ignores stays ignored in the program it
		// turns into, so this is one process that ignores the signal.
		Request:     client.StartRequest{Script: "trap '' TERM\nexec sleep 3600\n"},
		IgnoresTerm: true,
	},
}

// restartExperiment is experiment A.
type restartExperiment struct {
	// agentBinary is the agent under test.
	agentBinary string
	// dir is where the experiment keeps the agent's configuration and
	// state, and logs is where it keeps the journal of each row.
	dir, logs string
	progress  io.Writer
}

// run measures every combination and returns the rows it could take. An
// error names a row that was not valid; the other rows still count.
func (e *restartExperiment) run() ([]restartResult, []error) {
	var results []restartResult
	var problems []error
	defer restartUnit.uninstall()
	for _, config := range restartConfigs {
		for _, action := range restartActions {
			for _, tracked := range trackedCommands {
				name := fmt.Sprintf("restart: %s, %s, %s", config.Name, action.Name, tracked.Name)
				fmt.Fprintf(e.progress, "%s\n", name)
				result, err := e.row(config, action, tracked)
				if err != nil {
					problems = append(problems, fmt.Errorf("%s: %w", name, err))
					continue
				}
				results = append(results, result)
			}
		}
	}
	return results, problems
}

// row takes one measurement: a fresh agent under the unit, one tracked
// command, the action, and what is left afterwards.
func (e *restartExperiment) row(config restartConfig, action restartAction, tracked trackedCommand) (result restartResult, err error) {
	began := time.Now()
	stateDir := filepath.Join(e.dir, "state")
	var cleanup []func()
	defer func() {
		for _, step := range cleanup {
			step()
		}
		// Stopping comes after the processes are gone: a unit with a
		// command that ignores the termination signal would otherwise take
		// its whole stop timeout to stop.
		_ = systemctl("stop", string(restartUnit))
		_ = systemctl("reset-failed", string(restartUnit))
		e.keepJournal(began, config, action, tracked)
		_ = os.RemoveAll(stateDir)
	}()

	if err := e.startAgent(config, stateDir); err != nil {
		return result, err
	}
	agent, err := e.connect(stateDir)
	if err != nil {
		return result, err
	}
	process, err := startTracked(agent.client, tracked)
	if err != nil {
		return result, err
	}
	cleanup = append(cleanup, process.runner.kill, process.command.kill)

	result = restartResult{
		Config: config.Name, Action: action.Name, Command: tracked.Name,
		AgentGroup:   cgroupOf(agent.pid),
		RunnerGroup:  process.runner.group(),
		CommandGroup: process.command.group(),
	}
	if !strings.HasSuffix(result.AgentGroup, "/"+string(restartUnit)) || result.RunnerGroup != result.AgentGroup {
		return result, fmt.Errorf("agent in %q and runner in %q, expected both in the unit's control group",
			result.AgentGroup, result.RunnerGroup)
	}
	if config.Scope {
		if err := moveToScope(runnerScope, process.runner.PID, process.command.PID); err != nil {
			return result, err
		}
		cleanup = append(cleanup, func() { _ = systemctl("stop", string(runnerScope)) })
		result.RunnerGroup, result.CommandGroup = process.runner.group(), process.command.group()
	}

	started := time.Now()
	if err := action.do(); err != nil {
		return result, err
	}
	result.Took = time.Since(started)
	after, err := restartUnit.state()
	if err != nil {
		return result, err
	}
	result.UnitAfter = after.String()
	result.RunnerSurvived, result.CommandSurvived = process.runner.alive(), process.command.alive()
	result.RunnerGroupAfter, result.CommandGroupAfter = process.runner.group(), process.command.group()

	if !after.running() {
		if err := systemctl("start", string(restartUnit)); err != nil {
			return result, err
		}
	}
	next, err := e.connect(stateDir)
	if err != nil {
		return result, err
	}
	if next.pid == agent.pid {
		return result, errors.New("the agent that answers afterwards is the one from before the action")
	}
	result.Reported, err = reportedBy(next.client, process.id)
	return result, err
}

// startAgent installs the unit for one row and starts it, with a state
// location that no earlier row has used.
func (e *restartExperiment) startAgent(config restartConfig, stateDir string) error {
	if err := os.RemoveAll(stateDir); err != nil {
		return err
	}
	// Port 0 lets the system choose; the agent writes the port it got to
	// listen.json. A relative state_dir is resolved against the directory
	// of the file, so the absolute path is given.
	configFile := filepath.Join(e.dir, "agent.json")
	settings, err := json.Marshal(map[string]any{"listen": "127.0.0.1:0", "state_dir": stateDir})
	if err != nil {
		return err
	}
	if err := os.WriteFile(configFile, settings, 0o644); err != nil {
		return err
	}
	text, err := unitFile("remote-agent under a systemd unit (experiment A)",
		[]string{e.agentBinary, "serve", "--dev", "--config", configFile}, config.Settings)
	if err != nil {
		return err
	}
	if err := restartUnit.install(text); err != nil {
		return err
	}
	if err := systemctl("start", string(restartUnit)); err != nil {
		return err
	}
	properties, err := restartUnit.properties("KillMode")
	if err != nil {
		return err
	}
	if properties["KillMode"] != config.KillMode {
		return fmt.Errorf("the unit has KillMode=%s, expected %s", properties["KillMode"], config.KillMode)
	}
	return nil
}

// servingAgent is an agent that answers, and the process it is.
type servingAgent struct {
	client *client.Client
	pid    int
}

// connect waits for the agent that the unit runs now and returns a client
// for it.
//
// listen.json stays when an agent ends, so the file counts only when it
// names the unit's main process.
func (e *restartExperiment) connect(stateDir string) (servingAgent, error) {
	var agent servingAgent
	var last error
	ok := waitFor(30*time.Second, func() bool {
		agent, last = connectOnce(filepath.Join(stateDir, "agent", "listen.json"))
		return last == nil
	})
	if !ok {
		return agent, fmt.Errorf("the agent did not serve: %w", last)
	}
	return agent, nil
}

func connectOnce(listenFile string) (servingAgent, error) {
	state, err := restartUnit.state()
	if err != nil {
		return servingAgent{}, err
	}
	content, err := os.ReadFile(listenFile)
	if err != nil {
		return servingAgent{}, err
	}
	var listen struct {
		Address string `json:"address"`
		PID     int    `json:"pid"`
	}
	if err := json.Unmarshal(content, &listen); err != nil {
		return servingAgent{}, err
	}
	if listen.PID != state.MainPID || !state.running() {
		return servingAgent{}, fmt.Errorf("listen.json names process %d, the unit is %s with main process %d",
			listen.PID, state, state.MainPID)
	}
	c, err := client.New("http://" + listen.Address)
	if err != nil {
		return servingAgent{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Agent(ctx); err != nil {
		return servingAgent{}, err
	}
	return servingAgent{client: c, pid: listen.PID}, nil
}

// trackedProcess is a process the agent tracks, with the two operating
// system processes behind it.
type trackedProcess struct {
	id              string
	runner, command identity
}

// startTracked starts the command through the API and returns once it runs
// and is what the row needs it to be.
func startTracked(c *client.Client, tracked trackedCommand) (trackedProcess, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	started, _, err := c.StartProcess(ctx, tracked.Request)
	if err != nil {
		return trackedProcess{}, err
	}
	process := trackedProcess{id: started.ID}
	var last error
	ok := waitFor(20*time.Second, func() bool {
		process.command, last = runningCommand(ctx, c, started.ID, tracked)
		return last == nil
	})
	if !ok {
		return process, fmt.Errorf("the command did not get going: %w", last)
	}
	// The runner starts the command itself, so it is the command's parent.
	stat, err := readStat(process.command.PID)
	if err != nil {
		return process, err
	}
	if args := commandLineOf(stat.Parent); len(args) < 2 || args[1] != "runner" {
		return process, fmt.Errorf("the parent of the command is %v, not a runner", args)
	}
	process.runner, err = identify(stat.Parent)
	return process, err
}

// runningCommand returns the process of a command once the agent reports
// it running and it has become the sleep that the row is about. Before
// that the script is still a shell that has not yet set the signal aside.
func runningCommand(ctx context.Context, c *client.Client, id string, tracked trackedCommand) (identity, error) {
	p, err := c.Process(ctx, id)
	if err != nil {
		return identity{}, err
	}
	if p.State != client.StateRunning || p.PID == 0 {
		return identity{}, fmt.Errorf("the process is %s", p.State)
	}
	if name := programOf(p.PID); name != "sleep" {
		return identity{}, fmt.Errorf("the command is still %q", name)
	}
	ignored, err := ignoresSignal(p.PID, syscall.SIGTERM)
	if err != nil {
		return identity{}, err
	}
	if ignored != tracked.IgnoresTerm {
		return identity{}, fmt.Errorf("the command ignores SIGTERM: %t, expected %t", ignored, tracked.IgnoresTerm)
	}
	return identify(p.PID)
}

// reportedBy returns what an agent says about a process, in the words of
// the API.
func reportedBy(c *client.Client, id string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := c.Process(ctx, id)
	if err != nil {
		return "", err
	}
	if p.State != client.StateFinished {
		return "`" + p.State + "`", nil
	}
	text := "`" + p.Outcome + "`"
	if p.ExitCode != nil {
		text += fmt.Sprintf(", exit code %d", *p.ExitCode)
	}
	if p.InterruptReason != "" {
		text += ", `" + p.InterruptReason + "`"
	}
	return text, nil
}

// keepJournal saves what systemd and the agent logged during one row.
func (e *restartExperiment) keepJournal(since time.Time, config restartConfig, action restartAction, tracked trackedCommand) {
	title := fmt.Sprintf("%s / %s / %s", config.Name, action.Name, tracked.Name)
	appendLog(filepath.Join(e.logs, "restart.log"), title, restartUnit.journal(since))
}

// appendLog adds one titled section to a log file kept beside the report.
func appendLog(path, title, text string) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintf(file, "=== %s\n%s\n\n", title, text)
}
