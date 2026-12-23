package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/bhilton/remote-agent/client"
)

const (
	warmups      = 5
	observations = 100
)

type commands struct {
	First, FirstStartup      float64
	Direct, Startup, Outcome []float64
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func (e *experiment) measureCommands(ctx context.Context, a agent) error {
	argv := []string{e.helper, "steps", "out:ok", "err:ok", "exit:0"}
	c := &e.Commands
	var err error
	c.First, c.FirstStartup, err = tracked(ctx, a, argv)
	if err != nil {
		return err
	}
	for i := -warmups; i < observations; i++ {
		var out, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Stdout, cmd.Stderr = &out, &stderr
		start := time.Now()
		err := cmd.Run()
		elapsed := time.Since(start)
		if err != nil {
			return err
		}
		if out.String() != "ok" || stderr.String() != "ok" || elapsed <= 0 {
			return errors.New("invalid direct command result")
		}
		if i >= 0 {
			c.Direct = append(c.Direct, ms(elapsed))
		}
	}
	for i := -warmups; i < observations; i++ {
		elapsed, startup, err := tracked(ctx, a, argv)
		if err != nil {
			return err
		}
		if i >= 0 {
			c.Outcome = append(c.Outcome, elapsed)
			c.Startup = append(c.Startup, startup)
		}
	}
	return nil
}

func tracked(ctx context.Context, a agent, argv []string) (float64, float64, error) {
	req := client.StartRequest{ExpectedInstanceID: a.ready.InstanceID, Argv: argv}
	opts := client.ProcessOptions{Wait: true, IncludeOutput: true}
	start := time.Now()
	p, created, err := a.StartProcess(ctx, req, opts)
	elapsed := time.Since(start)
	if err != nil {
		return 0, 0, err
	}
	startup, err := checkCommand(p, created, elapsed)
	if err != nil {
		return 0, 0, err
	}
	return ms(elapsed), ms(startup), a.DeleteProcess(ctx, p.ID)
}

func checkCommand(p *client.Process, created bool, elapsed time.Duration) (time.Duration, error) {
	if !created || p.State != client.StateFinished || p.Outcome != client.OutcomeExited || p.ExitCode == nil || *p.ExitCode != 0 {
		return 0, fmt.Errorf("invalid tracked result: created=%t state=%s outcome=%s", created, p.State, p.Outcome)
	}
	for _, stream := range []*client.CapturedOutput{p.Stdout, p.Stderr} {
		if stream == nil || stream.More || string(stream.Data) != "ok" || stream.Size != 2 {
			return 0, errors.New("unexpected command output")
		}
	}
	if p.StartedAt == nil || p.AcceptedAt.IsZero() {
		return 0, errors.New("missing command timestamps")
	}
	startup := p.StartedAt.Sub(p.AcceptedAt)
	// Each wall timestamp is truncated independently to milliseconds.
	if elapsed <= 0 || startup < 0 || startup >= elapsed+time.Millisecond {
		return 0, fmt.Errorf("impossible startup %s for elapsed %s", startup, elapsed)
	}
	return startup, nil
}
