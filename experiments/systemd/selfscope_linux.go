//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	// selfScopeUnit is the unit whose main process stands in for the agent
	// in the first measurement of experiment D.
	selfScopeUnit = unit("remote-agent-experiment-selfscope.service")
	// selfScopePrefix starts the name of every scope a runner of
	// experiment D asks for. Each request uses a name of its own.
	selfScopePrefix = "remote-agent-experiment-selfscope-"
	// scopeAttempts is how often the second measurement asks on each bus.
	scopeAttempts = 20
)

// selfScopeActions are what the first measurement does to the unit. Unlike
// experiment A it does not start the unit again: nothing has to answer
// afterwards.
var selfScopeActions = []restartAction{
	{Name: "`systemctl restart`", do: func() error { return systemctl("restart", string(selfScopeUnit)) }},
	{Name: "`systemctl stop`", do: func() error { return systemctl("stop", string(selfScopeUnit)) }},
	{Name: "`SIGKILL` to the main process", do: selfScopeUnit.killMain},
}

// selfScopeExperiment is experiment D: a runner that asks systemd for a
// scope of its own, from inside the process, over D-Bus.
type selfScopeExperiment struct {
	// self is this program, which plays the agent and the runner.
	self string
	// dir holds the records of the runners and a copy of this program that
	// the standard user may run. logs is where the journals are kept.
	dir, logs string
	user      *standardUser
	progress  io.Writer
	// requests counts the scopes asked for, to give each a name of its
	// own.
	requests int
}

// run takes the measurements and returns the rows it could take. An error
// names a measurement that was not valid; the other rows still count.
func (e *selfScopeExperiment) run() (selfScopeResults, []error) {
	var results selfScopeResults
	if err := e.prepare(); err != nil {
		return results, []error{fmt.Errorf("selfscope: %w", err)}
	}
	defer selfScopeUnit.uninstall()
	// A scope that a failed row left behind.
	defer func() { _ = systemctl("stop", selfScopePrefix+"*.scope") }()

	var problems []error
	for _, action := range selfScopeActions {
		name := "selfscope: survival, " + action.Name
		fmt.Fprintln(e.progress, name)
		result, err := e.survivalRow(action)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", name, err))
			continue
		}
		results.Survival = append(results.Survival, result)
	}
	for _, bus := range []string{busSystem, busPrivate} {
		fmt.Fprintf(e.progress, "selfscope: %d requests over the %s bus\n", scopeAttempts, bus)
		result, err := e.busRow(bus)
		if err != nil {
			problems = append(problems, fmt.Errorf("selfscope: bus %s: %w", bus, err))
			continue
		}
		results.Buses = append(results.Buses, result)
	}
	fmt.Fprintln(e.progress, "selfscope: requests by a standard user")
	user, err := e.userRows()
	results.User = user
	if err != nil {
		problems = append(problems, fmt.Errorf("selfscope: standard user: %w", err))
	}
	return results, problems
}

// prepare makes the directory for the records, which a runner of the
// standard user must be able to write to, and puts a copy of this program
// there. The program may be in a directory the standard user cannot enter,
// such as a home directory.
func (e *selfScopeExperiment) prepare() error {
	if err := os.RemoveAll(e.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		return err
	}
	// Writable by everyone, and like /tmp nobody removes another's file.
	if err := os.Chmod(e.dir, 0o777|os.ModeSticky); err != nil {
		return err
	}
	content, err := os.ReadFile(e.self)
	if err != nil {
		return err
	}
	copied := filepath.Join(e.dir, "systemd-experiment")
	if err := os.WriteFile(copied, content, 0o755); err != nil {
		return err
	}
	e.self = copied
	return nil
}

// nextScope returns the name of a scope that no request used before, and
// the file its runner writes its record to.
func (e *selfScopeExperiment) nextScope() (scope unit, record string) {
	e.requests++
	name := selfScopePrefix + strconv.Itoa(e.requests)
	return unit(name + ".scope"), filepath.Join(e.dir, name+".json")
}

// survivalRow takes one row of the first measurement: a unit whose main
// process starts a runner, the runner's request for a scope, one action on
// the unit, and what is left of the scope once the survivors are killed.
func (e *selfScopeExperiment) survivalRow(action restartAction) (result scopeSurvivalResult, err error) {
	began := time.Now()
	scope, recordFile := e.nextScope()
	var record scopeRecord
	defer func() {
		record.Standin.kill()
		record.Command.kill()
		_ = systemctl("stop", string(selfScopeUnit))
		_ = systemctl("reset-failed", string(selfScopeUnit))
		_ = systemctl("stop", string(scope))
		log := filepath.Join(e.logs, "selfscope.log")
		appendLog(log, action.Name+" / unit", selfScopeUnit.journal(began))
		appendLog(log, action.Name+" / scope", scope.journal(began))
	}()

	options := selfScopeOptions{Bus: busSystem, Scope: string(scope), Record: recordFile, Once: recordFile + ".started"}
	if err := e.startAgent(options); err != nil {
		return result, err
	}
	record, err = waitForRecord(recordFile)
	if err != nil {
		return result, err
	}
	state, err := selfScopeUnit.state()
	if err != nil {
		return result, err
	}
	result = scopeSurvivalResult{
		Action:             action.Name,
		AgentGroup:         cgroupOf(state.MainPID),
		StandinGroupBefore: record.GroupBefore,
		StandinGroup:       record.Standin.group(),
		CommandGroup:       record.Command.group(),
	}
	if err := checkInScope(record, result, scope); err != nil {
		return result, err
	}

	started := time.Now()
	if err := action.do(); err != nil {
		return result, err
	}
	result.Took = time.Since(started)
	after, err := selfScopeUnit.state()
	if err != nil {
		return result, err
	}
	result.UnitAfter = after.String()
	result.StandinSurvived, result.CommandSurvived = record.Standin.alive(), record.Command.alive()
	result.StandinGroupAfter, result.CommandGroupAfter = record.Standin.group(), record.Command.group()

	record.Standin.kill()
	record.Command.kill()
	result.ScopeAfterKill, err = scopeAfterKill(scope)
	return result, err
}

// startAgent installs the unit, with default settings, and starts it.
func (e *selfScopeExperiment) startAgent(options selfScopeOptions) error {
	text, err := unitFile("stand-in for an agent whose runner asks for a scope (experiment D)",
		append([]string{e.self}, options.arguments("agent")...), nil)
	if err != nil {
		return err
	}
	if err := selfScopeUnit.install(text); err != nil {
		return err
	}
	return systemctl("start", string(selfScopeUnit))
}

// checkInScope makes sure that the row measures what it is meant to: the
// runner was started in the unit's control group, moved itself into the
// scope, and started its command there.
func checkInScope(record scopeRecord, result scopeSurvivalResult, scope unit) error {
	if !record.Worked {
		return fmt.Errorf("the runner did not get its scope: %s", record.outcome())
	}
	if !inScope(result.AgentGroup, string(selfScopeUnit)) || result.StandinGroupBefore != result.AgentGroup {
		return fmt.Errorf("the agent is in %q and the runner started in %q, expected both in the unit's control group",
			result.AgentGroup, result.StandinGroupBefore)
	}
	if !inScope(result.StandinGroup, string(scope)) || result.CommandGroup != result.StandinGroup {
		return fmt.Errorf("the runner is in %q and its command in %q, expected both in %s",
			result.StandinGroup, result.CommandGroup, scope)
	}
	return nil
}

// scopeAfterKill says whether systemd forgets a scope once its processes
// have been killed, which is what CollectMode is for.
func scopeAfterKill(scope unit) (string, error) {
	const limit = 10 * time.Second
	var line string
	var err error
	gone := waitFor(limit, func() bool {
		line, err = scope.listing()
		return err != nil || line == ""
	})
	switch {
	case err != nil:
		return "", err
	case gone:
		return "gone", nil
	default:
		return fmt.Sprintf("still listed after %s: `%s`", limit, line), nil
	}
}

// busRow takes the second measurement for one bus.
func (e *selfScopeExperiment) busRow(bus string) (scopeBusResult, error) {
	result := scopeBusResult{Bus: bus}
	for range scopeAttempts {
		attempt, err := e.attempt(bus, false, nil)
		if err != nil {
			return result, err
		}
		result.Attempts = append(result.Attempts, attempt)
	}
	return result, nil
}

// userRows takes the third measurement. Each request is made by a runner
// that runs as the standard user, first without a user manager and then
// with one.
func (e *selfScopeExperiment) userRows() ([]scopeUserResult, error) {
	uid, err := e.user.uid()
	if err != nil {
		return nil, err
	}
	// A system unit is not told where the user's runtime directory is; the
	// agent's unit would set this.
	environment := []string{"XDG_RUNTIME_DIR=/run/user/" + uid}
	var results []scopeUserResult
	try := func(what, bus string) error {
		attempt, err := e.attempt(bus, true, environment)
		if err == nil {
			results = append(results, scopeUserResult{What: what, Attempt: attempt})
		}
		return err
	}

	if err := stopUserManager(uid); err != nil {
		return results, err
	}
	if err := try("`system`: the system bus", busSystem); err != nil {
		return results, err
	}
	if err := try("`user`: the user's bus while the user has no user manager", busUser); err != nil {
		return results, err
	}
	if err := startUserManager(uid); err != nil {
		return results, err
	}
	// Without a bus of the user's the request below fails, and its row
	// says so.
	_ = waitForUserBus(uid)
	if err := try("`user`: the user's bus once lingering is enabled, which starts a user manager", busUser); err != nil {
		return results, err
	}
	err = try("`user-private`: the user manager's own socket, with lingering enabled", busUserPrivate)
	return results, err
}

// attempt starts one runner in a transient service of its own, which asks
// for a scope over bus and exits. With asUser the service runs as the
// standard user. The error is for a runner that recorded nothing; a
// refusal is in the attempt.
func (e *selfScopeExperiment) attempt(bus string, asUser bool, environment []string) (scopeAttempt, error) {
	scope, recordFile := e.nextScope()
	defer func() { _ = systemctl("stop", string(scope)) }()
	options := selfScopeOptions{Bus: bus, Scope: string(scope), Record: recordFile, Exit: true}
	args := []string{"--wait", "--collect", "--quiet"}
	if asUser {
		args = append(args, "--property=User="+rightsUser)
	}
	for _, variable := range environment {
		args = append(args, "--setenv="+variable)
	}
	args = append(append(args, "--", e.self), options.arguments("runner")...)
	output, runErr := command("systemd-run", args...)
	record, err := readScopeRecord(recordFile)
	appendLog(filepath.Join(e.logs, "selfscope.log"), "request over "+bus+" for "+string(scope),
		fmt.Sprintf("%v\n%s\n%+v", runErr, output, record.scopeAttempt))
	if err != nil {
		return scopeAttempt{}, errors.Join(fmt.Errorf("the runner recorded nothing: %w", err), runErr)
	}
	if runErr != nil {
		return scopeAttempt{}, runErr
	}
	return record.scopeAttempt, nil
}

// waitForRecord waits until a runner has written its record.
func waitForRecord(path string) (scopeRecord, error) {
	var record scopeRecord
	var err error
	ok := waitFor(15*time.Second, func() bool {
		record, err = readScopeRecord(path)
		return err == nil
	})
	if !ok {
		return record, fmt.Errorf("the runner wrote no record: %w", err)
	}
	return record, nil
}
