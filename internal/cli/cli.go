// Package cli is the command line of the remote-agent binary.
//
// The agent role is started as "remote-agent serve --config <path> [--dev]".
// That command line is a contract with whatever starts the agent (ADR 0019).
// No setting is read from the environment.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/bhilton/remote-agent/internal/agent"
)

// Exit codes.
const (
	// ExitOK means the agent ran and was asked to stop.
	ExitOK = 0
	// ExitFailed means the agent could not start, or stopped with an error.
	ExitFailed = 1
	// ExitUsage means the command line was wrong.
	ExitUsage = 2
)

const usage = `Usage:
  remote-agent serve --config <path> [--dev]

Options of serve:
  --config <path>  the configuration file; required unless --dev is given
  --dev            developer mode: authentication and encryption are off
`

// Run executes the command line in args, which excludes the program name, and
// returns the exit code. Messages go to stderr.
func Run(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return ExitUsage
	}
	switch args[0] {
	case "serve":
		return serve(ctx, args[1:], stderr)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stderr, usage)
		return ExitOK
	default:
		fmt.Fprintf(stderr, "remote-agent: unknown command %q\n\n%s", args[0], usage)
		return ExitUsage
	}
}

func serve(ctx context.Context, args []string, stderr io.Writer) int {
	opts, err := parseServe(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stderr, usage)
		return ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "remote-agent: %v\n\n%s", err, usage)
		return ExitUsage
	}
	opts.Stderr = stderr
	if err := agent.Run(ctx, opts); err != nil {
		fmt.Fprintf(stderr, "remote-agent: %v\n", err)
		return ExitFailed
	}
	return ExitOK
}

// parseServe reads the options of the serve command.
func parseServe(args []string) (agent.Options, error) {
	var opts agent.Options
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	// The flag package would print its own messages and usage. Run prints
	// them, so that every message has the same form.
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.ConfigPath, "config", "", "")
	flags.BoolVar(&opts.Dev, "dev", false, "")
	if err := flags.Parse(args); err != nil {
		return agent.Options{}, err
	}
	if flags.NArg() > 0 {
		return agent.Options{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return opts, nil
}
