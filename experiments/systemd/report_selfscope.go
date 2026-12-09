package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// selfScopeResults are the rows of experiment D, one list for each of its
// measurements. The fourth, what is left of a scope, is part of each row
// of the first.
type selfScopeResults struct {
	Survival []scopeSurvivalResult
	Buses    []scopeBusResult
	User     []scopeUserResult
}

// scopeSurvivalResult is one row of the first measurement: a runner that
// moved itself into a scope, and one thing done to the unit of the agent
// that started it.
type scopeSurvivalResult struct {
	Action string
	// Took is how long the action took until systemd had finished with it.
	Took time.Duration
	// UnitAfter is the state of the unit right after the action.
	UnitAfter string
	// StandinSurvived and CommandSurvived say whether the runner stand-in
	// and its command were still the same running processes afterwards.
	StandinSurvived, CommandSurvived bool
	// Control groups: of the agent stand-in; of the runner before its
	// request and after it; of the command, which the runner started once
	// it was in the scope; and of the survivors after the action.
	AgentGroup, StandinGroupBefore, StandinGroup, CommandGroup string
	StandinGroupAfter, CommandGroupAfter                       string
	// ScopeAfterKill is what `systemctl list-units --all` shows of the
	// scope once the experiment has killed the survivors.
	ScopeAfterKill string
}

// scopeBusResult is the second measurement for one bus: every attempt,
// each by a fresh process.
type scopeBusResult struct {
	Bus      string
	Attempts []scopeAttempt
}

// scopeUserResult is one row of the third measurement: a request made by
// a standard user.
type scopeUserResult struct {
	What    string
	Attempt scopeAttempt
}

func (s selfScopeResults) empty() bool {
	return len(s.Survival) == 0 && len(s.Buses) == 0 && len(s.User) == 0
}

// write renders experiment D as Markdown.
func (s selfScopeResults) write(w io.Writer) {
	fmt.Fprintln(w, "\n## D. A process that asks for a scope of its own")
	if len(s.Survival) > 0 {
		fmt.Fprintln(w, "\nD1. A runner in a scope it asked for, as root over the system bus, under a unit with default settings:")
		fmt.Fprintln(w)
		table(w, scopeSurvivalHeader, scopeSurvivalRows(s.Survival))
		fmt.Fprintln(w, "\nControl groups in D1:")
		fmt.Fprintln(w)
		table(w, scopeGroupHeader, scopeGroupRows(s.Survival))
	}
	if len(s.Buses) > 0 {
		fmt.Fprintln(w, "\nD2. The request as root, each attempt by a fresh process inside a unit of its own:")
		fmt.Fprintln(w)
		table(w, scopeBusHeader, scopeBusRows(s.Buses))
	}
	if len(s.User) > 0 {
		fmt.Fprintln(w, "\nD3. The request by a standard user, inside a system unit with `User=`:")
		fmt.Fprintln(w)
		table(w, scopeUserHeader, scopeUserRows(s.User))
	}
	if len(s.Survival) > 0 {
		fmt.Fprintln(w, "\nD4. The scopes of D1 once the experiment had killed the survivors:")
		fmt.Fprintln(w)
		table(w, scopeLeftoverHeader, scopeLeftoverRows(s.Survival))
	}
}

var scopeSurvivalHeader = []string{"Done to the unit", "Took", "Unit right after", "Runner", "Command"}

func scopeSurvivalRows(results []scopeSurvivalResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{
			r.Action, seconds(r.Took), r.UnitAfter,
			survived(r.StandinSurvived), survived(r.CommandSurvived),
		})
	}
	return rows
}

var scopeGroupHeader = []string{
	"Done to the unit", "Agent", "Runner before its request", "Runner after its request",
	"Command", "Survivors afterwards",
}

func scopeGroupRows(results []scopeSurvivalResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		after := code(distinct([]string{r.StandinGroupAfter, r.CommandGroupAfter}, func(s string) string { return s }))
		if after == "" {
			after = "none survived"
		}
		rows = append(rows, []string{
			r.Action, code([]string{r.AgentGroup}), code([]string{r.StandinGroupBefore}),
			code([]string{r.StandinGroup}), code([]string{r.CommandGroup}), after,
		})
	}
	return rows
}

var scopeBusHeader = []string{
	"Bus", "Worked", "Connecting: median", "Connecting: largest",
	"Request until in the scope: median", "Request until in the scope: largest", "Failures",
}

// scopeBusRows shows each bus with how often the request worked and how
// long it took. Connecting is timed over the attempts that connected, and
// the request over those that worked.
func scopeBusRows(results []scopeBusResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		var connects, requests []time.Duration
		var failures []string
		succeeded := 0
		for _, a := range r.Attempts {
			if a.Connected {
				connects = append(connects, a.Connect)
			}
			if a.Worked {
				succeeded++
				requests = append(requests, a.Request)
			} else {
				failures = append(failures, a.outcome())
			}
		}
		connectMedian, connectLargest := medianAndLargest(connects)
		requestMedian, requestLargest := medianAndLargest(requests)
		failed := strings.Join(distinct(failures, func(s string) string { return s }), "<br>")
		if failed == "" {
			failed = "none"
		}
		rows = append(rows, []string{
			busLabel(r.Bus), fmt.Sprintf("%d of %d", succeeded, len(r.Attempts)),
			millis(connectMedian, len(connects)), millis(connectLargest, len(connects)),
			millis(requestMedian, len(requests)), millis(requestLargest, len(requests)),
			failed,
		})
	}
	return rows
}

var scopeUserHeader = []string{"What was tried", "Result", "Control group before", "Control group after"}

func scopeUserRows(results []scopeUserResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{
			r.What, r.Attempt.outcome(),
			code([]string{r.Attempt.GroupBefore}), code([]string{r.Attempt.GroupAfter}),
		})
	}
	return rows
}

var scopeLeftoverHeader = []string{"Done to the unit", "The scope afterwards"}

func scopeLeftoverRows(results []scopeSurvivalResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{r.Action, r.ScopeAfterKill})
	}
	return rows
}

// busLabel names a bus in the report, with where it is.
func busLabel(bus string) string {
	where := map[string]string{
		busSystem:      "the system bus",
		busPrivate:     "systemd's own socket, `/run/systemd/private`",
		busUser:        "the user's bus, `$XDG_RUNTIME_DIR/bus`",
		busUserPrivate: "the user manager's own socket, `$XDG_RUNTIME_DIR/systemd/private`",
	}[bus]
	if where == "" {
		return "`" + bus + "`"
	}
	return "`" + bus + "`: " + where
}

// medianAndLargest returns the median and the largest of the durations,
// or zero for both when there are none. The median of an even number of
// values is the mean of the two in the middle.
func medianAndLargest(durations []time.Duration) (median, largest time.Duration) {
	if len(durations) == 0 {
		return 0, 0
	}
	sorted := slices.Clone(durations)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	median = sorted[middle]
	if len(sorted)%2 == 0 {
		median = (sorted[middle-1] + sorted[middle]) / 2
	}
	return median, sorted[len(sorted)-1]
}

// millis shows a duration in milliseconds, or that there was nothing to
// measure when count is zero.
func millis(d time.Duration, count int) string {
	if count == 0 {
		return "none"
	}
	return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
}
