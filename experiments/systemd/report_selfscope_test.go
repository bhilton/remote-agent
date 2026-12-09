package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMedianAndLargest(t *testing.T) {
	ms := func(values ...int) []time.Duration {
		var durations []time.Duration
		for _, v := range values {
			durations = append(durations, time.Duration(v)*time.Millisecond)
		}
		return durations
	}
	cases := []struct {
		name            string
		durations       []time.Duration
		median, largest time.Duration
	}{
		{"none", nil, 0, 0},
		{"one", ms(7), 7 * time.Millisecond, 7 * time.Millisecond},
		{"odd, unsorted", ms(9, 1, 5), 5 * time.Millisecond, 9 * time.Millisecond},
		// The mean of the two in the middle.
		{"even, unsorted", ms(10, 2, 4, 30), 7 * time.Millisecond, 30 * time.Millisecond},
	}
	for _, c := range cases {
		before := slices.Clone(c.durations)
		median, largest := medianAndLargest(c.durations)
		if median != c.median || largest != c.largest {
			t.Errorf("%s: median %s and largest %s, want %s and %s", c.name, median, largest, c.median, c.largest)
		}
		if !slices.Equal(c.durations, before) {
			t.Errorf("%s: medianAndLargest reordered its argument", c.name)
		}
	}
}

func TestReportOfExperimentD(t *testing.T) {
	const (
		unitGroup  = "/system.slice/remote-agent-experiment-selfscope.service"
		scopeGroup = "/system.slice/remote-agent-experiment-selfscope-1.scope"
	)
	worked := func(connect, request int) scopeAttempt {
		return scopeAttempt{
			Connected: true, Worked: true,
			Connect: time.Duration(connect) * time.Millisecond, Request: time.Duration(request) * time.Millisecond,
		}
	}
	refused := scopeAttempt{
		Connected: true, Connect: 100 * time.Millisecond,
		ErrorName: "org.freedesktop.DBus.Error.AccessDenied", ErrorMessage: "Access denied",
	}
	r := report{SelfScope: selfScopeResults{
		Survival: []scopeSurvivalResult{
			{
				Action: "`systemctl restart`", Took: 200 * time.Millisecond, UnitAfter: "active, running",
				StandinSurvived: true, CommandSurvived: true,
				AgentGroup: unitGroup, StandinGroupBefore: unitGroup, StandinGroup: scopeGroup, CommandGroup: scopeGroup,
				StandinGroupAfter: scopeGroup, CommandGroupAfter: scopeGroup, ScopeAfterKill: "gone",
			},
			{
				Action: "`systemctl stop`", UnitAfter: "inactive, dead",
				AgentGroup: unitGroup, StandinGroupBefore: unitGroup, StandinGroup: scopeGroup, CommandGroup: scopeGroup,
				ScopeAfterKill: "still listed after 10s: `x.scope loaded active running`",
			},
		},
		Buses: []scopeBusResult{
			// Connecting is timed over the attempts that connected, the
			// request over those that worked.
			{Bus: busSystem, Attempts: []scopeAttempt{worked(1, 3), worked(3, 5), refused, {ErrorMessage: "no socket"}}},
			{Bus: busPrivate, Attempts: []scopeAttempt{{ErrorMessage: "no socket"}}},
		},
		User: []scopeUserResult{
			{What: "`system`: the system bus", Attempt: scopeAttempt{
				Connected: true, GroupBefore: "/system.slice/run-u1.service", GroupAfter: "/system.slice/run-u1.service",
				ErrorName: "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired", ErrorMessage: "Interactive authentication required.",
			}},
			{What: "`user`: with a user manager", Attempt: scopeAttempt{
				Connected: true, Worked: true, GroupBefore: "/system.slice/run-u2.service",
				GroupAfter: "/user.slice/user-1001.slice/user@1001.service/app.slice/remote-agent-experiment-selfscope-9.scope",
			}},
		},
	}}
	var text strings.Builder
	r.write(&text)
	for _, line := range []string{
		"## D. A process that asks for a scope of its own",
		"| `systemctl restart` | under 1 s | active, running | survived | survived |",
		"| `systemctl stop` | under 1 s | inactive, dead | ended | ended |",
		"| `systemctl restart` | `" + unitGroup + "` | `" + unitGroup + "` | `" + scopeGroup + "` | `" + scopeGroup + "` | `" + scopeGroup + "` |",
		"| `systemctl stop` | `" + unitGroup + "` | `" + unitGroup + "` | `" + scopeGroup + "` | `" + scopeGroup + "` | none survived |",
		"| `system`: the system bus | 2 of 4 | 3.0 ms | 100.0 ms | 4.0 ms | 5.0 ms | refused: `org.freedesktop.DBus.Error.AccessDenied`: Access denied<br>could not connect: no socket |",
		"| `private`: systemd's own socket, `/run/systemd/private` | 0 of 1 | none | none | none | none | could not connect: no socket |",
		"| `system`: the system bus | refused: `org.freedesktop.DBus.Error.InteractiveAuthorizationRequired`: Interactive authentication required. | `/system.slice/run-u1.service` | `/system.slice/run-u1.service` |",
		"| `user`: with a user manager | works | `/system.slice/run-u2.service` | `/user.slice/user-1001.slice/user@1001.service/app.slice/remote-agent-experiment-selfscope-9.scope` |",
		"| `systemctl restart` | gone |",
		"| `systemctl stop` | still listed after 10s: `x.scope loaded active running` |",
	} {
		if !strings.Contains(text.String(), line+"\n") {
			t.Errorf("the report lacks the line\n%s\nin\n%s", line, text.String())
		}
	}
}

func TestReportLeavesOutExperimentDWhenItDidNotRun(t *testing.T) {
	var text strings.Builder
	(&report{}).write(&text)
	if strings.Contains(text.String(), "## D.") {
		t.Errorf("the report has a section for experiment D:\n%s", text.String())
	}
}
