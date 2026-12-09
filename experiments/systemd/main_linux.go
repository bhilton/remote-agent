//go:build linux

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdout, os.Stderr))
}

// dispatch runs the part of the program that the first argument names.
func dispatch(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "run":
		return runExperiments(args[1:], stdout, stderr)
	case "standin":
		return standin(args[1:])
	case "selfscope":
		return selfScope(args[1:])
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
}

const usage = "usage: systemd run -agent PATH [-report FILE] [-logs DIR] [-work-dir DIR] [-only LIST]"

// experimentNames are the values of -only, in the order the experiments
// run.
var experimentNames = []string{"restart", "handover", "rights", "selfscope"}

// runOptions is the command line of "run".
type runOptions struct {
	// Agent is the agent binary to put under the unit.
	Agent string
	// Report is the file the report is written to, besides stdout.
	Report string
	// Logs is the directory for the journal of each row.
	Logs string
	// WorkDir holds the configuration and state of the agent under test.
	WorkDir string
	// Only names the experiments to run.
	Only []string
}

func parseRunOptions(args []string, stderr io.Writer) (runOptions, error) {
	var o runOptions
	var only string
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&o.Agent, "agent", "", "the remote-agent binary to measure")
	flags.StringVar(&o.Report, "report", "", "file to write the report to as well")
	flags.StringVar(&o.Logs, "logs", "", "directory for the journal of each row (default: logs under -work-dir)")
	flags.StringVar(&o.WorkDir, "work-dir", "/var/tmp/remote-agent-systemd-experiment", "directory for configuration and state")
	flags.StringVar(&only, "only", strings.Join(experimentNames, ","), "experiments to run")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	o.Only = strings.Split(only, ",")
	for _, name := range o.Only {
		if !slices.Contains(experimentNames, name) {
			return o, fmt.Errorf("unknown experiment %q; there are %s", name, strings.Join(experimentNames, ", "))
		}
	}
	if o.Logs == "" {
		o.Logs = filepath.Join(o.WorkDir, "logs")
	}
	var err error
	if o.Agent, err = filepath.Abs(o.Agent); err != nil {
		return o, err
	}
	if _, err := os.Stat(o.Agent); err != nil {
		return o, fmt.Errorf("-agent: %w", err)
	}
	return o, nil
}

// runExperiments runs the experiments that were asked for and writes the
// report. It returns 1 when a measurement was not valid; what the valid
// ones show never changes the exit code.
func runExperiments(args []string, stdout, stderr io.Writer) int {
	options, err := parseRunOptions(args, stderr)
	if err == nil {
		err = requireSystemd()
	}
	if err != nil {
		fmt.Fprintf(stderr, "systemd experiment: %v\n", err)
		return 2
	}
	result, err := measure(options, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "systemd experiment: %v\n", err)
		return 1
	}
	result.write(stdout)
	if options.Report != "" {
		if err := writeReport(result, options.Report); err != nil {
			fmt.Fprintf(stderr, "systemd experiment: %v\n", err)
			return 1
		}
	}
	if len(result.Invalid) > 0 {
		return 1
	}
	return 0
}

// measure runs the experiments. Progress goes to progress, so that the
// report on stdout stays in one piece.
func measure(options runOptions, progress io.Writer) (*report, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{options.WorkDir, options.Logs} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	result := &report{Environment: describeEnvironment()}
	invalid := func(problems ...error) {
		for _, problem := range problems {
			if problem != nil {
				result.Invalid = append(result.Invalid, problem.Error())
			}
		}
	}
	if slices.Contains(options.Only, "restart") {
		experiment := restartExperiment{agentBinary: options.Agent, dir: options.WorkDir, logs: options.Logs, progress: progress}
		rows, problems := experiment.run()
		result.Restart = rows
		invalid(problems...)
	}
	if slices.Contains(options.Only, "handover") {
		experiment := handoverExperiment{self: self, dir: filepath.Join(options.WorkDir, "handover"), logs: options.Logs, progress: progress}
		rows, problems := experiment.run()
		result.Handover = rows
		invalid(problems...)
	}
	// The rights and selfscope experiments both need a standard user. It
	// is created once, by whichever asks first.
	user := &standardUser{}
	defer user.remove()
	if slices.Contains(options.Only, "rights") {
		experiment := rightsExperiment{user: user, logs: options.Logs, progress: progress}
		rows, err := experiment.run()
		result.Rights = rows
		if err != nil {
			invalid(fmt.Errorf("rights: %w", err))
		}
	}
	if slices.Contains(options.Only, "selfscope") {
		experiment := selfScopeExperiment{self: self, dir: filepath.Join(options.WorkDir, "selfscope"), logs: options.Logs, user: user, progress: progress}
		results, problems := experiment.run()
		result.SelfScope = results
		invalid(problems...)
	}
	return result, nil
}

func writeReport(result *report, path string) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	result.write(file)
	return errors.Join(file.Sync(), file.Close())
}
