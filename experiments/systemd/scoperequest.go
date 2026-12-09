package main

import (
	"errors"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// The request that puts a process into a transient scope unit of its own:
// the method StartTransientUnit of systemd's manager object.
const (
	systemdBusName   = "org.freedesktop.systemd1"
	systemdObject    = dbus.ObjectPath("/org/freedesktop/systemd1")
	startTransient   = "org.freedesktop.systemd1.Manager.StartTransientUnit"
	scopeCollectMode = "inactive-or-failed"
)

// unitProperty is one property of a transient unit, a pair of a name and a
// typed value (D-Bus signature "(sv)").
type unitProperty struct {
	Name  string
	Value dbus.Variant
}

// auxiliaryUnit is an element of the last argument of StartTransientUnit,
// which names further units to create with the first (signature
// "(sa(sv))"). A scope needs none, but the argument must be there.
type auxiliaryUnit struct {
	Name       string
	Properties []unitProperty
}

// scopeProperties returns the properties of a scope that takes over the
// process pid.
//
// PIDs is an array of unsigned 32-bit numbers: systemd refuses the request
// when the value has another type. CollectMode makes systemd forget the
// scope once it is empty, also when its processes were killed, so that a
// runner that ends leaves no unit behind.
func scopeProperties(pid int, description string) []unitProperty {
	return []unitProperty{
		{Name: "PIDs", Value: dbus.MakeVariant([]uint32{uint32(pid)})},
		{Name: "Description", Value: dbus.MakeVariant(description)},
		{Name: "CollectMode", Value: dbus.MakeVariant(scopeCollectMode)},
	}
}

// inScope reports whether a control group, as /proc/<pid>/cgroup names it,
// is that of the scope unit with the given name.
func inScope(group, scope string) bool {
	return strings.HasSuffix(group, "/"+scope)
}

// dbusErrorOf returns the name and message of a D-Bus error inside err,
// such as "org.freedesktop.DBus.Error.AccessDenied". ok is false when err
// does not hold one: the request then failed before systemd answered.
func dbusErrorOf(err error) (name, message string, ok bool) {
	// godbus returns the error answer to a call as a value, not a pointer.
	if answer, ok := errors.AsType[dbus.Error](err); ok {
		return answer.Name, answer.Error(), true
	}
	return "", "", false
}

// failureOf returns what the report shows of an error: the name and
// message of the D-Bus error inside it, or no name and the whole text.
func failureOf(err error) (name, message string) {
	if name, message, ok := dbusErrorOf(err); ok {
		return name, message
	}
	return "", err.Error()
}

// The buses a process can reach systemd on, by the names the stand-in's
// -bus flag takes.
const (
	// busSystem is the system bus, through the bus daemon.
	busSystem = "system"
	// busPrivate is the system manager's own socket, without a bus daemon.
	// Only root may connect.
	busPrivate = "private"
	// busUser is the user's bus, through a bus daemon of the user's, at
	// $XDG_RUNTIME_DIR/bus.
	busUser = "user"
	// busUserPrivate is the user manager's own socket, at
	// $XDG_RUNTIME_DIR/systemd/private.
	busUserPrivate = "user-private"
)

// scopeBuses are the values of -bus.
var scopeBuses = []string{busSystem, busPrivate, busUser, busUserPrivate}

// scopeAttempt is what one process recorded about its request for a scope.
type scopeAttempt struct {
	Bus string `json:"bus"`
	// Scope is the name of the unit asked for.
	Scope  string `json:"scope"`
	Worked bool   `json:"worked"`
	// Connected is false when the process did not reach systemd at all.
	Connected bool `json:"connected"`
	// ErrorName is the D-Bus error systemd answered with, and ErrorMessage
	// its text. Without a D-Bus error, ErrorMessage says what failed.
	ErrorName    string `json:"error_name,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	// Connect is how long connecting took, authentication included, and
	// Request how long it took from sending the request until the process
	// found itself in the scope.
	Connect time.Duration `json:"connect_ns"`
	Request time.Duration `json:"request_ns"`
	// GroupBefore and GroupAfter are the control group of the process
	// before the request and after it.
	GroupBefore string `json:"cgroup_before"`
	GroupAfter  string `json:"cgroup_after"`
}

// outcome says in the words of the report what came of the request.
func (a scopeAttempt) outcome() string {
	if a.Worked {
		return worked
	}
	failure := a.ErrorMessage
	if a.ErrorName != "" {
		failure = "`" + a.ErrorName + "`: " + failure
	}
	switch {
	case !a.Connected:
		return "could not connect: " + failure
	case a.ErrorName != "":
		return "refused: " + failure
	default:
		return "failed: " + failure
	}
}

// worked is the result of a request that systemd granted.
const worked = "works"
