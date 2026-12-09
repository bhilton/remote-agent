package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/godbus/dbus/v5"
)

// systemd checks the type of every argument and property of the request. A
// wrong type cannot be found on this machine, only as a refusal on a Linux
// machine, so the types are checked here.

func TestTheRequestHasTheSignatureSystemdExpects(t *testing.T) {
	// The signature that busctl is given for the same request in
	// moveToScope.
	const want = "ssa(sv)a(sa(sv))"
	got := dbus.SignatureOf("example.scope", "fail", scopeProperties(42, "example"), []auxiliaryUnit{})
	if got.String() != want {
		t.Errorf("the request has the signature %q, want %q", got, want)
	}
}

func TestScopePropertiesNameTheProcessAndLetSystemdForgetTheScope(t *testing.T) {
	properties := scopeProperties(4242, "a runner")
	type expected struct {
		signature string
		value     any
	}
	want := map[string]expected{
		"PIDs":        {"au", []uint32{4242}},
		"Description": {"s", "a runner"},
		"CollectMode": {"s", "inactive-or-failed"},
	}
	if len(properties) != len(want) {
		t.Fatalf("%d properties, want %d: %v", len(properties), len(want), properties)
	}
	for _, p := range properties {
		w, ok := want[p.Name]
		if !ok {
			t.Errorf("unexpected property %s", p.Name)
			continue
		}
		if got := p.Value.Signature().String(); got != w.signature {
			t.Errorf("%s has the type %q, want %q", p.Name, got, w.signature)
		}
		if got := fmt.Sprint(p.Value.Value()); got != fmt.Sprint(w.value) {
			t.Errorf("%s is %s, want %v", p.Name, got, w.value)
		}
	}
}

func TestInScopeComparesTheWholeLastName(t *testing.T) {
	cases := []struct {
		group, scope string
		want         bool
	}{
		{"/system.slice/runner-1.scope", "runner-1.scope", true},
		{"/user.slice/user-1001.slice/user@1001.service/app.slice/runner-1.scope", "runner-1.scope", true},
		// A scope whose name ends in the other's name is another scope.
		{"/system.slice/other-runner-1.scope", "runner-1.scope", false},
		{"/system.slice/agent.service", "runner-1.scope", false},
		{"", "runner-1.scope", false},
	}
	for _, c := range cases {
		if got := inScope(c.group, c.scope); got != c.want {
			t.Errorf("inScope(%q, %q) = %t, want %t", c.group, c.scope, got, c.want)
		}
	}
}

func TestDBusErrorsKeepTheirNameThroughWrapping(t *testing.T) {
	const name = "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired"
	const message = "Interactive authentication required."
	err := fmt.Errorf("StartTransientUnit x.scope: %s: %w", name, dbus.Error{Name: name, Body: []any{message}})
	gotName, gotMessage, ok := dbusErrorOf(err)
	if !ok || gotName != name || gotMessage != message {
		t.Errorf("dbusErrorOf(%v) = %q, %q, %t", err, gotName, gotMessage, ok)
	}
	plain := errors.New("dial unix /run/user/1001/bus: connect: no such file or directory")
	if _, _, ok := dbusErrorOf(plain); ok {
		t.Error("an error without a D-Bus error counts as one")
	}
	if gotName, gotMessage := failureOf(plain); gotName != "" || gotMessage != plain.Error() {
		t.Errorf("failureOf(%v) = %q, %q", plain, gotName, gotMessage)
	}
}

func TestAttemptOutcomeInTheWordsOfTheReport(t *testing.T) {
	cases := map[string]scopeAttempt{
		"works": {Connected: true, Worked: true},
		"could not connect: no such file or directory": {ErrorMessage: "no such file or directory"},
		"refused: `org.freedesktop.DBus.Error.AccessDenied`: Access denied": {
			Connected: true, ErrorName: "org.freedesktop.DBus.Error.AccessDenied", ErrorMessage: "Access denied",
		},
		"failed: the process is still in the unit": {Connected: true, ErrorMessage: "the process is still in the unit"},
		// A bus daemon may refuse the connection itself.
		"could not connect: `org.freedesktop.DBus.Error.AccessDenied`: Access denied": {
			ErrorName: "org.freedesktop.DBus.Error.AccessDenied", ErrorMessage: "Access denied",
		},
	}
	for want, attempt := range cases {
		if got := attempt.outcome(); got != want {
			t.Errorf("%+v shows as %q, want %q", attempt, got, want)
		}
	}
}

func TestScopeBusesAreTheValuesTheReportNames(t *testing.T) {
	// A bus the report has no words for would show as a bare name.
	for _, bus := range scopeBuses {
		if label := busLabel(bus); label == "`"+bus+"`" {
			t.Errorf("the report has no description of the bus %q", bus)
		}
	}
}
