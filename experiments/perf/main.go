// Command perf measures PERF-1 on a single machine (ADR 0044).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/state"
)

type metadata struct {
	Machine, Revision, OS, OSBuild, Arch, CPU, Storage, Filesystem, Scanning, Go string
}

type report struct {
	Environment metadata
	Commands    commands
	Samples     map[string][]float64
	Summary     map[string]summary
	Resources   map[string][]window
}

type summary struct {
	Count                 int
	Min, Median, P95, Max float64
}

// summarize uses the nearest rank for p95 and preserves observation order.
func summarize(samples []float64) summary {
	v := slices.Clone(samples)
	slices.Sort(v)
	n := len(v)
	return summary{n, v[0], (v[(n-1)/2] + v[n/2]) / 2, v[(95*n-1)/100], v[n-1]}
}

type experiment struct {
	agent, helper, scratch string
	commandsOnly           bool
	report
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "sleep" {
		// Bound the lifetime even if the measuring process goes away.
		time.Sleep(5 * time.Minute)
		return
	}
	var e experiment
	m := &e.Environment
	m.OS, m.Arch, m.Go = runtime.GOOS, runtime.GOARCH, runtime.Version()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	flag.StringVar(&e.agent, "agent", "./remote-agent"+ext, "agent executable")
	flag.StringVar(&e.helper, "helper", "./testprog"+ext, "testprog executable")
	flag.StringVar(&e.scratch, "scratch", os.TempDir(), "parent for temporary data")
	flag.BoolVar(&e.commandsOnly, "commands-only", false, "measure only short commands")
	output := flag.String("report", "report.json", "JSON report")
	flag.StringVar(&m.Machine, "machine", "development", "hosted, development or representative")
	flag.StringVar(&m.Revision, "revision", "unknown", "source revision")
	flag.StringVar(&m.OSBuild, "os-build", "unknown", "OS release and build")
	flag.StringVar(&m.CPU, "cpu", "unknown", "processor model")
	flag.StringVar(&m.Storage, "storage", "unknown", "storage type")
	flag.StringVar(&m.Filesystem, "filesystem", "unknown", "scratch filesystem")
	flag.StringVar(&m.Scanning, "scanning", "unknown", "file scanning context")
	flag.Parse()
	if flag.NArg() != 0 || !slices.Contains([]string{"hosted", "development", "representative"}, m.Machine) {
		flag.Usage()
		os.Exit(2)
	}
	if err := e.run(context.Background()); err != nil {
		log.Fatal(err)
	}
	if err := writeJSON(*output, e.report); err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(e.Summary); err != nil {
		log.Fatal(err)
	}
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func (e *experiment) run(ctx context.Context) error {
	for _, path := range []*string{&e.agent, &e.helper, &e.scratch} {
		abs, err := filepath.Abs(*path)
		if err != nil {
			return err
		}
		*path = abs
	}
	e.Samples = make(map[string][]float64)
	e.Summary = make(map[string]summary)
	if err := e.withAgent(ctx, e.measureCommands); err != nil {
		return fmt.Errorf("commands: %w", err)
	}
	e.Summary["direct_ms"] = summarize(e.Commands.Direct)
	e.Summary["startup_ms"] = summarize(e.Commands.Startup)
	e.Summary["outcome_ms"] = summarize(e.Commands.Outcome)
	if e.commandsOnly {
		return nil
	}
	if err := e.withAgent(ctx, e.measureList); err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if err := e.measureResources(ctx); err != nil {
		return fmt.Errorf("resources: %w", err)
	}
	if err := e.withAgent(ctx, e.measureTransfers); err != nil {
		return fmt.Errorf("transfers: %w", err)
	}
	for name, samples := range e.Samples {
		e.Summary[name] = summarize(samples)
	}
	return nil
}

type agent struct {
	*client.Client
	pid    int
	root   string
	layout state.Layout
}

func (e *experiment) withAgent(ctx context.Context, measure func(context.Context, agent) error) (err error) {
	dir, err := os.MkdirTemp(e.scratch, "perf-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	config := filepath.Join(dir, "config.json")
	root := filepath.Join(dir, "state")
	if err := writeJSON(config, map[string]string{"listen": "127.0.0.1:0", "state_dir": root}); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, e.agent, "serve", "--dev", "--config", config)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() { _ = cmd.Process.Kill(); <-exited }()
	a := agent{pid: cmd.Process.Pid, root: dir, layout: state.NewLayout(root)}
	deadline := time.After(time.Minute)
	for {
		data, err := os.ReadFile(a.layout.ListenFile())
		if err == nil {
			var info state.ListenInfo
			if err := json.Unmarshal(data, &info); err != nil {
				return err
			}
			if info.PID != a.pid {
				return errors.New("unexpected agent PID")
			}
			a.Client, err = client.New("http://" + info.Address)
			if err != nil {
				return err
			}
			if _, err := a.Agent(ctx); err != nil {
				return err
			}
			return measure(ctx, a)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-exited:
			return errors.New("agent exited before listening")
		case <-deadline:
			return errors.New("agent did not publish listen address")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
