// Command remote-agent runs on a system under test. It serves an HTTP API
// through which a remote controller runs and supervises processes there.
//
// See the cli package for the command line.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bhilton/remote-agent/internal/cli"
)

func main() {
	os.Exit(run())
}

// run is separate from main so that the deferred stop runs before os.Exit.
func run() int {
	// An interrupt or a termination request stops the agent in an orderly
	// way. Windows delivers Ctrl+C and Ctrl+Break as os.Interrupt and has no
	// SIGTERM; the name exists there, so this compiles for every target.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
}
