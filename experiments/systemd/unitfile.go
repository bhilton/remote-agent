package main

import (
	"fmt"
	"strings"
)

// unitFile returns the text of a service unit that runs command with the
// given lines in its [Service] section. A unit without further lines is
// what "default settings" means in the report: Type=simple,
// KillMode=control-group, Restart=no, and it runs as root.
//
// The unit has no [Install] section. The experiment starts it by name and
// never enables it.
func unitFile(description string, command []string, settings []string) (string, error) {
	for _, word := range command {
		// systemd splits ExecStart at spaces and reads quotes, "%" and "$"
		// in it. The experiment has no need for any of them, so a word that
		// would need quoting is refused instead of quoted.
		if word == "" || strings.ContainsAny(word, " \t\n\"'\\%$;") {
			return "", fmt.Errorf("unit file: %q cannot be written into ExecStart without quoting", word)
		}
	}
	var text strings.Builder
	fmt.Fprintf(&text, "[Unit]\nDescription=%s\n\n[Service]\n", description)
	fmt.Fprintf(&text, "ExecStart=%s\n", strings.Join(command, " "))
	for _, line := range settings {
		fmt.Fprintf(&text, "%s\n", line)
	}
	return text.String(), nil
}

// unitState is what systemd says about a unit at one moment.
type unitState struct {
	// Active and Sub are the ActiveState and SubState properties, such as
	// "active" and "running", or "failed" and "failed".
	Active, Sub string
	// Result is why a unit ended: "success", "signal", "exit-code",
	// "start-limit-hit" and others.
	Result string
	// MainPID is the process systemd takes for the service, or 0.
	MainPID int
	// Restarts is systemd's restart counter for the unit. It counts a
	// restart that systemd scheduled and then refused, so it is not the
	// number of times the command ran again.
	Restarts int
}

// running reports whether the unit counts as started.
func (s unitState) running() bool { return s.Active == "active" }

// settled reports whether systemd has nothing in progress for the unit.
func (s unitState) settled() bool {
	return s.Active == "active" || s.Active == "inactive" || s.Active == "failed"
}

// String is the state as the report shows it, for example
// "failed (result signal)".
func (s unitState) String() string {
	text := s.Active
	if s.Sub != "" && s.Sub != s.Active {
		text += ", " + s.Sub
	}
	if s.Result != "" && s.Result != "success" {
		text += " (result " + s.Result + ")"
	}
	return text
}
