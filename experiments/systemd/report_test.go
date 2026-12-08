package main

import (
	"strings"
	"testing"
	"time"
)

func TestUnitFileWithDefaultSettingsHasOnlyTheCommand(t *testing.T) {
	// "Default settings" in the report must mean that the unit sets
	// nothing: a line that slipped in would change what was measured.
	got, err := unitFile("example", []string{"/opt/agent", "serve", "--dev"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = "[Unit]\nDescription=example\n\n[Service]\nExecStart=/opt/agent serve --dev\n"
	if got != want {
		t.Errorf("unitFile =\n%s\nwant\n%s", got, want)
	}
}

func TestUnitFileAddsSettingsAndRefusesWordsThatNeedQuoting(t *testing.T) {
	got, err := unitFile("example", []string{"/opt/agent"}, []string{"KillMode=process", "Restart=always"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "ExecStart=/opt/agent\nKillMode=process\nRestart=always\n") {
		t.Errorf("unitFile =\n%s", got)
	}
	for _, word := range []string{"", "two words", "100%", "$HOME", `a"b`} {
		if _, err := unitFile("example", []string{"/opt/agent", word}, nil); err == nil {
			t.Errorf("unitFile accepted the word %q", word)
		}
	}
}

func TestUnitStateAsTheReportShowsIt(t *testing.T) {
	cases := map[string]unitState{
		"active, running":                     {Active: "active", Sub: "running", Result: "success"},
		"failed (result signal)":              {Active: "failed", Sub: "failed", Result: "signal"},
		"inactive, dead":                      {Active: "inactive", Sub: "dead", Result: "success"},
		"activating, auto-restart":            {Active: "activating", Sub: "auto-restart", Result: "success"},
		"failed (result start-limit-hit)":     {Active: "failed", Sub: "failed", Result: "start-limit-hit"},
		"deactivating, stop-sigterm":          {Active: "deactivating", Sub: "stop-sigterm"},
		"inactive, dead (result exit-code)":   {Active: "inactive", Sub: "dead", Result: "exit-code"},
		"active, exited (result exit-code)":   {Active: "active", Sub: "exited", Result: "exit-code"},
		"activating, start (result protocol)": {Active: "activating", Sub: "start", Result: "protocol"},
	}
	for want, state := range cases {
		if got := state.String(); got != want {
			t.Errorf("%+v shows as %q, want %q", state, got, want)
		}
	}
	if (unitState{Active: "activating", Sub: "auto-restart"}).settled() {
		t.Error("a unit that systemd is about to restart counts as settled")
	}
}

func TestReportHasOneRowForEachMeasurement(t *testing.T) {
	r := report{
		Environment: environment{Facts: [][2]string{{"systemd", "systemd 255"}}},
		Restart: []restartResult{
			{
				Config: "default settings", Action: "`systemctl restart`", Command: "ends on `SIGTERM`",
				Took: 300 * time.Millisecond, UnitAfter: "active, running", Reported: "`exited`, exit code 143",
				AgentGroup: "/system.slice/a.service", RunnerGroup: "/system.slice/a.service", CommandGroup: "/system.slice/a.service",
			},
			{
				Config: "default settings", Action: "`systemctl restart`", Command: "ignores `SIGTERM`",
				Took: 90*time.Second + 200*time.Millisecond, UnitAfter: "active, running", Reported: "`interrupted`, `runner_lost`",
				AgentGroup: "/system.slice/a.service", RunnerGroup: "/system.slice/a.service", CommandGroup: "/system.slice/a.service",
			},
			{
				Config: "`KillMode=process`", Action: "`systemctl restart`", Command: "ends on `SIGTERM`",
				Took: time.Second, UnitAfter: "active, running", RunnerSurvived: true, CommandSurvived: true, Reported: "`running`",
				AgentGroup: "/system.slice/a.service", RunnerGroup: "/system.slice/a.service", CommandGroup: "/system.slice/a.service",
				RunnerGroupAfter: "/system.slice/a.service", CommandGroupAfter: "/system.slice/a.service",
			},
		},
		Handover: []handoverResult{{
			Variant: "`Type=simple`", Successor: "killed", StartedAfterwards: 1, Serving: "nobody",
			Unit: "inactive, dead", MainProcess: "none", AfterStop: "nothing was running", OldGroup: "/system.slice/b.service", SuccessorGroup: "/system.slice/b.service",
		}},
		Rights:  []rightsResult{{What: "a scope", Result: "refused: a | b"}},
		Invalid: []string{"restart: something: not running"},
	}
	var text strings.Builder
	r.write(&text)
	for _, line := range []string{
		"| systemd | systemd 255 |",
		"| default settings | `systemctl restart` | ends on `SIGTERM` | under 1 s | active, running | ended | ended | `exited`, exit code 143 |",
		"| default settings | `systemctl restart` | ignores `SIGTERM` | 90 s | active, running | ended | ended | `interrupted`, `runner_lost` |",
		"| `KillMode=process` | `systemctl restart` | ends on `SIGTERM` | 1 s | active, running | survived | survived | `running` |",
		// One row for each kind of unit, however many rows it had.
		"| default settings | `/system.slice/a.service` | `/system.slice/a.service` | `/system.slice/a.service` | none survived |",
		"| `KillMode=process` | `/system.slice/a.service` | `/system.slice/a.service` | `/system.slice/a.service` | `/system.slice/a.service` |",
		"| `Type=simple` | killed | 1 | nobody | inactive, dead | none | nothing was running |",
		// A bar in a cell would start a new cell.
		`| a scope | refused: a \| b |`,
		"- restart: something: not running",
	} {
		if !strings.Contains(text.String(), line+"\n") {
			t.Errorf("the report lacks the line\n%s\nin\n%s", line, text.String())
		}
	}
}
