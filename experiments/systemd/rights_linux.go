//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// rightsUser is the standard user the experiment creates: no group but
	// its own, no entry in sudoers, nothing a deployment would have to
	// grant first.
	rightsUser = "ra-experiment"
	// rightsUnit runs as that user and stands for the agent's unit.
	rightsUnit = unit("remote-agent-experiment-rights.service")
)

// The two programs of the last row are told apart by how long they sleep.
var (
	sleepInUnit  = []string{"sleep", "3612"}
	sleepInScope = []string{"sleep", "3611"}
)

// rightsExperiment is experiment C. An agent that moves its runners out of
// the unit's control group has to ask systemd for a scope. Root may. This
// asks what a unit that runs as a standard user may do, because the agent
// must also run as one (PRIV-1).
type rightsExperiment struct {
	user     *standardUser
	logs     string
	progress io.Writer
}

// run tries each request and returns what came of it. An error means the
// experiment could not be set up.
func (e *rightsExperiment) run() ([]rightsResult, error) {
	fmt.Fprintln(e.progress, "rights: what a unit of a standard user may ask systemd for")
	uid, err := e.user.uid()
	if err != nil {
		return nil, err
	}
	// A program finds the user manager through these, which a login
	// session sets and a system unit does not.
	environment := []string{
		"XDG_RUNTIME_DIR=/run/user/" + uid,
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/" + uid + "/bus",
	}
	scope := []string{"systemd-run", "--scope", "--quiet", "--collect", "true"}
	userScope := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "true"}

	results := []rightsResult{
		e.try("`systemd-run --scope`: a scope from the system manager", nil, scope),
		e.try("`systemd-run --user --scope` while the user has no user manager", environment, userScope),
	}
	if err := startUserManager(uid); err != nil {
		return results, err
	}
	withManager := e.try("`systemd-run --user --scope` once lingering is enabled for the user, which starts a user manager", environment, userScope)
	results = append(results, withManager)
	if withManager.Result != worked {
		return results, nil
	}
	survival, err := e.stopUnitAroundScope(environment)
	if err != nil {
		return results, err
	}
	return append(results, survival), nil
}

// try runs one command as the standard user, inside a transient system
// unit, and says whether it worked.
func (e *rightsExperiment) try(what string, environment, request []string) rightsResult {
	args := []string{"--wait", "--collect", "--pipe", "--quiet", "--property=User=" + rightsUser}
	for _, variable := range environment {
		args = append(args, "--setenv="+variable)
	}
	args = append(append(args, "--"), request...)
	output, err := exec.Command("systemd-run", args...).CombinedOutput()
	text := strings.Join(strings.Fields(string(output)), " ")
	appendLog(filepath.Join(e.logs, "rights.log"), what, fmt.Sprintf("%v\n%s", err, output))
	if err != nil {
		return rightsResult{What: what, Result: "refused: " + text}
	}
	return rightsResult{What: what, Result: worked}
}

// stopUnitAroundScope starts a unit as the standard user whose command
// starts one program in a scope of the user manager and then stays, the
// way an agent and a runner would. It stops the unit and says whether the
// program in the scope is still there.
func (e *rightsExperiment) stopUnitAroundScope(environment []string) (rightsResult, error) {
	what := "Stopping a unit of that user after its command started a program with `systemd-run --user --scope`"
	script := fmt.Sprintf("systemd-run --user --scope --quiet --collect %s & exec %s",
		strings.Join(sleepInScope, " "), strings.Join(sleepInUnit, " "))
	args := []string{"--unit=" + string(rightsUnit), "--collect", "--quiet", "--property=User=" + rightsUser}
	for _, variable := range environment {
		args = append(args, "--setenv="+variable)
	}
	args = append(args, "--", "/bin/sh", "-c", script)
	if _, err := command("systemd-run", args...); err != nil {
		return rightsResult{}, err
	}
	began := time.Now()
	defer func() {
		_ = systemctl("stop", string(rightsUnit))
		appendLog(filepath.Join(e.logs, "rights.log"), what, rightsUnit.journal(began.Add(-time.Second)))
	}()

	inUnit, inScope, err := waitForSleepers()
	if err != nil {
		return rightsResult{}, err
	}
	defer inScope.kill()
	unitGroup, scopeGroup := inUnit.group(), inScope.group()
	if unitGroup == scopeGroup {
		return rightsResult{What: what, Result: fmt.Sprintf("the program stayed in the unit's control group, `%s`", unitGroup)}, nil
	}
	if err := systemctl("stop", string(rightsUnit)); err != nil {
		return rightsResult{}, err
	}
	result := fmt.Sprintf("the program was in `%s`, the unit in `%s`; after the stop the program ", scopeGroup, unitGroup)
	if inScope.alive() {
		result += "still runs"
	} else {
		result += "is gone"
	}
	return rightsResult{What: what, Result: result}, nil
}

// waitForSleepers finds the two programs of stopUnitAroundScope once the
// second has left the shell that started it, and the control group it
// started in.
func waitForSleepers() (inUnit, inScope identity, err error) {
	ok := waitFor(15*time.Second, func() bool {
		unitPIDs, scopePIDs := findByCommandLine(sleepInUnit...), findByCommandLine(sleepInScope...)
		if len(unitPIDs) != 1 || len(scopePIDs) != 1 {
			return false
		}
		inUnit, err = identify(unitPIDs[0])
		if err != nil {
			return false
		}
		inScope, err = identify(scopePIDs[0])
		return err == nil
	})
	if !ok {
		return inUnit, inScope, errors.Join(errors.New("the unit's programs did not both start"), err)
	}
	return inUnit, inScope, nil
}

// standardUser is the user of rightsUser, shared by the experiments that
// need one, so that a run creates and removes it once.
type standardUser struct {
	created bool
	id      string
	err     error
}

// uid creates the user the first time it is asked for and returns its
// user ID.
func (u *standardUser) uid() (string, error) {
	if !u.created {
		u.created = true
		u.id, u.err = createUser()
	}
	return u.id, u.err
}

// remove removes the user, if uid was ever asked for.
func (u *standardUser) remove() {
	if u.created {
		removeUser()
	}
}

// createUser makes the standard user and returns its user ID.
func createUser() (string, error) {
	// The user may be left from a run that was interrupted.
	if _, err := command("id", "-u", rightsUser); err != nil {
		if _, err := command("useradd", "--create-home", "--shell", "/bin/sh", rightsUser); err != nil {
			return "", err
		}
	}
	return command("id", "-u", rightsUser)
}

// startUserManager enables lingering, which makes systemd run a user
// manager for a user who is not logged in, and waits for that manager.
func startUserManager(uid string) error {
	if _, err := command("loginctl", "enable-linger", rightsUser); err != nil {
		return err
	}
	socket := "/run/user/" + uid + "/systemd/private"
	if !waitFor(30*time.Second, func() bool { _, err := os.Stat(socket); return err == nil }) {
		return fmt.Errorf("no user manager for %s: %s did not appear", rightsUser, socket)
	}
	return nil
}

// stopUserManager disables lingering and waits until the user manager is
// gone, which is when its runtime directory is removed. Another experiment
// may have left lingering enabled.
//
// logind keeps a user manager for UserStopDelaySec (10 seconds by default)
// after it is no longer needed, so the wait is long.
func stopUserManager(uid string) error {
	if _, err := command("loginctl", "disable-linger", rightsUser); err != nil {
		return err
	}
	// It fails when the user has no session, which is the usual case.
	_, _ = command("loginctl", "terminate-user", rightsUser)
	runtimeDir := "/run/user/" + uid
	gone := waitFor(time.Minute, func() bool {
		_, err := os.Stat(runtimeDir)
		return errors.Is(err, fs.ErrNotExist)
	})
	if !gone {
		return fmt.Errorf("the user manager of %s did not stop: %s is still there", rightsUser, runtimeDir)
	}
	return nil
}

// waitForUserBus waits a while for the user's bus socket, which a user
// manager opens shortly after its own socket. It reports whether the socket
// is there: a system without a bus for each user has none, and that is a
// result, not a failure.
func waitForUserBus(uid string) bool {
	socket := "/run/user/" + uid + "/bus"
	return waitFor(15*time.Second, func() bool { _, err := os.Stat(socket); return err == nil })
}

// removeUser undoes createUser and startUserManager. Each step may find
// nothing to do.
func removeUser() {
	_, _ = command("loginctl", "disable-linger", rightsUser)
	_, _ = command("loginctl", "terminate-user", rightsUser)
	_, _ = command("userdel", "--remove", "--force", rightsUser)
}
