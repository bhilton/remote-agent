// Package cli is the command line of the remote-agent binary.
//
// The agent role is started as "remote-agent serve --config <path> [--dev]".
// That command line is a contract with whatever starts the agent (ADR 0019).
// No setting is read from the environment.
//
// The runner role is started by the agent itself, as "remote-agent runner
// --process-dir <path> --containment <mechanism>" (ADR 0009). The serving
// agent starts the runner from its own binary.
package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/alecthomas/kong"

	"github.com/bhilton/remote-agent/internal/agent"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/runner"
)

// Exit codes.
const (
	// ExitOK means the agent ran and was asked to stop, or help was shown.
	ExitOK = 0
	// ExitFailed means the agent could not start, or stopped with an error.
	ExitFailed = 1
	// ExitUsage means the command line was wrong.
	ExitUsage = 2
)

const description = "An agent that runs on a system under test and serves an API\n" +
	"through which a remote controller runs and supervises processes there."

// commandLine is the whole command line. Each field with a cmd tag is one
// command. A field must not get an env tag: settings never come from the
// environment (ADR 0019).
type commandLine struct {
	Serve  serveCommand  `cmd:"" help:"Run the agent."`
	Runner runnerCommand `cmd:"" help:"Run one tracked process. The agent starts this itself."`
	Probe  probeCommand  `cmd:"" name:"containment-probe" hidden:""`
}

// serveCommand is "remote-agent serve".
type serveCommand struct {
	Config string `placeholder:"PATH" help:"The configuration file. Required unless --dev is given."`
	Dev    bool   `help:"Developer mode: authentication and encryption are off."`
}

// invocation carries what a command needs besides its own options.
type invocation struct {
	stdout io.Writer
	ctx    context.Context
	stderr io.Writer
}

// Run starts the agent and returns when it stops.
func (c *serveCommand) Run(inv *invocation) error {
	return agent.Run(inv.ctx, agent.Options{ConfigPath: c.Config, Dev: c.Dev, Stderr: inv.stderr})
}

// runnerCommand is "remote-agent runner". runner.Command builds this command
// line; the two must change together.
type runnerCommand struct {
	Containment string `required:"" help:"The containment mechanism selected at agent startup."`
	ProcessDir  string `required:"" placeholder:"PATH" help:"The directory of the process in the state location."`
}

// Validate rejects incompatible mechanisms before opening the process directory.
func (c *runnerCommand) Validate() error {
	if runner.ForContainment(c.Containment) == nil {
		return fmt.Errorf("unsupported containment %q", c.Containment)
	}
	return nil
}

type probeCommand struct{}

// Run ignores the main context because the probe must survive SIGTERM.
func (*probeCommand) Run(inv *invocation) error { return runner.ProbeHelper(inv.stdout) }

// Run runs the process and returns when its outcome is recorded.
//
// The runner does not act on the interrupt or termination request that the
// program catches for the agent role. A runner that stopped there would
// leave its command running with nobody to record how it ends.
func (c *runnerCommand) Run(inv *invocation) error {
	return runner.ForContainment(c.Containment)(process.Dir(c.ProcessDir), inv.stderr)
}

// Run executes the command line in args, which excludes the program name, and
// returns the exit code. Help goes to stdout and every other message to
// stderr.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var line commandLine
	// For --help the parser prints the help text and then calls its exit
	// function, expecting the process to end. This function must return
	// instead of ending the process, so the request is only noted here.
	helpShown := false
	parser, err := kong.New(&line,
		kong.Name("remote-agent"),
		kong.Description(description),
		kong.Writers(stdout, stderr),
		kong.Exit(func(int) { helpShown = true }),
	)
	if err != nil {
		// Only a mistake in the struct tags above can cause this.
		fmt.Fprintf(stderr, "remote-agent: %v\n", err)
		return ExitFailed
	}
	parsed, err := parser.Parse(args)
	if helpShown {
		// The parser went on after printing help and may have reported
		// what the rest of the line lacks. Help was what was asked for.
		return ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "remote-agent: %v\nRun \"remote-agent --help\" for usage.\n", err)
		return ExitUsage
	}
	if err := parsed.Run(&invocation{stdout: stdout, ctx: ctx, stderr: stderr}); err != nil {
		fmt.Fprintf(stderr, "remote-agent: %v\n", err)
		return ExitFailed
	}
	return ExitOK
}
