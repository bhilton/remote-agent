// Command perf measures PERF-1 on a single machine (ADR 0044).
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/bhilton/remote-agent/client"
	"github.com/bhilton/remote-agent/internal/fileio"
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
	TLS         tlsDetails
	BatchCPU    map[string]batchCPU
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
	e.BatchCPU = make(map[string]batchCPU)
	if err := e.withAgent(ctx, e.measureTransfers); err != nil {
		return fmt.Errorf("transfers: %w", err)
	}
	if err := e.runAgent(ctx, true, e.measureTLS); err != nil {
		return fmt.Errorf("TLS: %w", err)
	}
	for name, samples := range e.Samples {
		e.Summary[name] = summarize(samples)
	}
	return nil
}

type agent struct {
	*client.Client
	pid       int
	root      string
	layout    state.Layout
	url       string
	tlsConfig *tls.Config
	ready     *client.AgentInfo
}

func (e *experiment) withAgent(ctx context.Context, measure func(context.Context, agent) error) error {
	return e.runAgent(ctx, false, measure)
}

func (e *experiment) runAgent(ctx context.Context, secure bool, measure func(context.Context, agent) error) (err error) {
	dir, err := os.MkdirTemp(e.scratch, "perf-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	config := filepath.Join(dir, "config.json")
	root := filepath.Join(dir, "state")
	settings := map[string]any{"listen": "127.0.0.1:0", "state_dir": root}
	if runtime.GOOS == "linux" {
		settings["processes"] = map[string]any{"containment": "process_group"}
	}
	a := agent{root: dir, layout: state.NewLayout(root)}
	args := []string{"serve", "--config", config}
	scheme := "http://"
	if secure {
		scheme = "https://"
		a.tlsConfig, err = provisionTLS(dir)
		if err != nil {
			return err
		}
		settings["tls"] = agentFiles(dir)
	} else {
		args = append(args, "--dev")
	}
	if err := writeJSON(config, settings); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, e.agent, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() { _ = cmd.Process.Kill(); <-exited }()
	a.pid = cmd.Process.Pid
	deadline := time.After(time.Minute)
	for {
		data, err := fileio.ReadFile(a.layout.ListenFile())
		if err == nil {
			var info state.ListenInfo
			if err := json.Unmarshal(data, &info); err != nil {
				return err
			}
			if info.PID != a.pid {
				return errors.New("unexpected agent PID")
			}
			a.url = scheme + info.Address
			transport := &http.Transport{TLSClientConfig: a.tlsConfig}
			defer transport.CloseIdleConnections()
			a.Client, err = client.New(a.url, client.WithHTTPClient(&http.Client{Transport: transport}))
			if err != nil {
				return err
			}
			var trace requestTrace
			a.ready, err = a.Agent(trace.context(ctx))
			if err != nil {
				return err
			}
			if err := checkAgent(a.ready, !secure, nil); err != nil {
				return err
			}
			if secure {
				if err := trace.checkFresh(); err != nil {
					return err
				}
				e.TLS = trace.details()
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
