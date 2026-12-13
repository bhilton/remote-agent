//go:build linux

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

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
}

func parseRunOptions(args []string, stderr io.Writer) (runOptions, error) {
	var o runOptions
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&o.Agent, "agent", "", "the remote-agent binary to measure")
	flags.StringVar(&o.Report, "report", "", "file to write the report to as well")
	flags.StringVar(&o.Logs, "logs", "", "directory for the journal of each row (default: logs under -work-dir)")
	flags.StringVar(&o.WorkDir, "work-dir", "/var/tmp/remote-agent-systemd-experiment", "directory for configuration and state")
	if err := flags.Parse(args); err != nil {
		return o, err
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

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprintln(stderr, "usage: systemd run -agent PATH [-report FILE] [-logs DIR] [-work-dir DIR]")
		return 2
	}
	options, err := parseRunOptions(args[1:], stderr)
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

// Progress goes to stderr so the report on stdout stays in one piece.
func measure(options runOptions, progress io.Writer) (*report, error) {
	for _, dir := range []string{options.WorkDir, options.Logs} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	result := &report{Environment: describeEnvironment()}
	experiment := restartExperiment{agentBinary: options.Agent, dir: options.WorkDir, logs: options.Logs, progress: progress}
	rows, problems := experiment.run()
	result.Restart = rows
	for _, problem := range problems {
		result.Invalid = append(result.Invalid, problem.Error())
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
