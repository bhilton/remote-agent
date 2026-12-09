package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// report is everything one run measured.
type report struct {
	Environment environment
	Restart     []restartResult
	Handover    []handoverResult
	Rights      []rightsResult
	SelfScope   selfScopeResults
	// Invalid lists measurements that could not be taken as planned. A run
	// with an entry here ends with a failure.
	Invalid []string
}

// environment describes the machine the measurements were taken on.
type environment struct {
	// Facts are pairs of a name and a value, in the order they are shown.
	Facts [][2]string
}

// restartResult is one row of the restart experiment: one command, tracked
// by a real agent under one kind of unit, and one thing done to that unit.
type restartResult struct {
	Config  string
	Action  string
	Command string
	// Took is how long the action took until systemd had finished with it.
	Took time.Duration
	// UnitAfter is the state of the unit right after the action, before
	// the experiment started it again where that was needed.
	UnitAfter string
	// RunnerSurvived and CommandSurvived say whether the same processes
	// were still running after the action.
	RunnerSurvived, CommandSurvived bool
	// Reported is what the agent that runs afterwards says about the
	// process.
	Reported string
	// Control groups before the action, and of the survivors after it.
	AgentGroup, RunnerGroup, CommandGroup string
	RunnerGroupAfter, CommandGroupAfter   string
}

// handoverResult is one row of the handover experiment.
type handoverResult struct {
	Variant string
	// Successor says what became of the instance that took over.
	Successor string
	// StartedAfterwards is how many further instances systemd started
	// once the old one had exited.
	StartedAfterwards int
	// Serving says which instance answers on the port in the end.
	Serving string
	// Unit is the state of the unit in the end, and MainProcess says what
	// systemd takes for its main process.
	Unit        string
	MainProcess string
	// AfterStop says what a stop of the unit at the end did to each
	// instance that was still running.
	AfterStop string
	// Control groups of the old instance and of its successor.
	OldGroup, SuccessorGroup string
}

// rightsResult is one row of the rights experiment.
type rightsResult struct {
	What   string
	Result string
}

// write renders the report as Markdown.
func (r *report) write(w io.Writer) {
	fmt.Fprintln(w, "## Environment")
	fmt.Fprintln(w)
	table(w, []string{"What", "Value"}, factRows(r.Environment.Facts))
	if len(r.Restart) > 0 {
		fmt.Fprintln(w, "\n## A. Restarting the unit while a process is tracked")
		fmt.Fprintln(w)
		table(w, restartHeader, restartRows(r.Restart))
		fmt.Fprintln(w, "\nControl groups in experiment A:")
		fmt.Fprintln(w)
		table(w, restartGroupHeader, restartGroupRows(r.Restart))
	}
	if len(r.Handover) > 0 {
		fmt.Fprintln(w, "\n## B. A main process that starts a successor and exits")
		fmt.Fprintln(w)
		table(w, handoverHeader, handoverRows(r.Handover))
		fmt.Fprintln(w, "\nControl groups in experiment B:")
		fmt.Fprintln(w)
		table(w, handoverGroupHeader, handoverGroupRows(r.Handover))
	}
	if len(r.Rights) > 0 {
		fmt.Fprintln(w, "\n## C. What a unit that runs as a standard user may ask for")
		fmt.Fprintln(w)
		table(w, []string{"What was tried", "Result"}, rightsRows(r.Rights))
	}
	if !r.SelfScope.empty() {
		r.SelfScope.write(w)
	}
	if len(r.Invalid) > 0 {
		fmt.Fprintln(w, "\n## Measurements that were not valid")
		fmt.Fprintln(w)
		for _, problem := range r.Invalid {
			fmt.Fprintf(w, "- %s\n", problem)
		}
	}
}

var restartHeader = []string{
	"Unit", "Done to the unit", "Command", "Took", "Unit right after",
	"Runner", "Command", "The agent reports afterwards",
}

func restartRows(results []restartResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{
			r.Config, r.Action, r.Command, seconds(r.Took), r.UnitAfter,
			survived(r.RunnerSurvived), survived(r.CommandSurvived), r.Reported,
		})
	}
	return rows
}

var restartGroupHeader = []string{
	"Unit", "Agent", "Runner before", "Command before", "Survivors afterwards",
}

// restartGroupRows has one row for each kind of unit. Every row of the
// experiment with that unit is expected to show the same control groups, so
// a second value in a cell is itself a finding.
func restartGroupRows(results []restartResult) [][]string {
	var rows [][]string
	for _, config := range distinct(results, func(r restartResult) string { return r.Config }) {
		of := func(field func(restartResult) string) string {
			var values []string
			for _, r := range results {
				if r.Config == config {
					values = append(values, field(r))
				}
			}
			return code(distinct(values, func(s string) string { return s }))
		}
		after := func(field func(restartResult) string) string {
			if text := of(field); text != "" {
				return text
			}
			return "none survived"
		}
		rows = append(rows, []string{
			config,
			of(func(r restartResult) string { return r.AgentGroup }),
			of(func(r restartResult) string { return r.RunnerGroup }),
			of(func(r restartResult) string { return r.CommandGroup }),
			after(func(r restartResult) string { return r.RunnerGroupAfter }),
		})
	}
	return rows
}

var handoverHeader = []string{
	"Unit", "The successor", "Instances systemd started afterwards",
	"The port is answered by", "Unit in the end", "Main process for systemd",
	"`systemctl stop` in the end",
}

func handoverRows(results []handoverResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{
			r.Variant, r.Successor, fmt.Sprint(r.StartedAfterwards), r.Serving,
			r.Unit, r.MainProcess, r.AfterStop,
		})
	}
	return rows
}

var handoverGroupHeader = []string{"Unit", "Old instance", "Successor"}

func handoverGroupRows(results []handoverResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{r.Variant, code([]string{r.OldGroup}), code([]string{r.SuccessorGroup})})
	}
	return rows
}

func rightsRows(results []rightsResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		rows = append(rows, []string{r.What, r.Result})
	}
	return rows
}

func factRows(facts [][2]string) [][]string {
	rows := make([][]string, 0, len(facts))
	for _, fact := range facts {
		rows = append(rows, []string{fact[0], fact[1]})
	}
	return rows
}

// table writes a Markdown table. A vertical bar inside a cell would end the
// cell, so it is escaped.
func table(w io.Writer, header []string, rows [][]string) {
	line := func(cells []string) {
		escaped := make([]string, len(cells))
		for i, cell := range cells {
			escaped[i] = strings.ReplaceAll(strings.ReplaceAll(cell, "|", `\|`), "\n", " ")
		}
		fmt.Fprintf(w, "| %s |\n", strings.Join(escaped, " | "))
	}
	line(header)
	line(slices.Repeat([]string{"---"}, len(header)))
	for _, row := range rows {
		line(row)
	}
}

// distinct returns the different non-empty keys of items, in the order they
// first appear.
func distinct[T any](items []T, key func(T) string) []string {
	var keys []string
	for _, item := range items {
		if k := key(item); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// code formats values as code, one to a line of a table cell.
func code(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			quoted = append(quoted, "`"+value+"`")
		}
	}
	return strings.Join(quoted, "<br>")
}

func survived(yes bool) string {
	if yes {
		return "survived"
	}
	return "ended"
}

// seconds shows a duration to the second. The experiment polls a few times
// a second, so anything finer would claim more than was measured.
func seconds(d time.Duration) string {
	if d < time.Second {
		return "under 1 s"
	}
	return fmt.Sprintf("%d s", int(d.Round(time.Second).Seconds()))
}
