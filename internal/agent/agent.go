// Package agent runs the agent role: it loads the configuration, opens the
// log, serves the API and stops when asked to.
package agent

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/internal/agentlog"
	"github.com/bhilton/remote-agent/internal/boot"
	"github.com/bhilton/remote-agent/internal/buildinfo"
	"github.com/bhilton/remote-agent/internal/config"
	"github.com/bhilton/remote-agent/internal/process"
	"github.com/bhilton/remote-agent/internal/runner"
	"github.com/bhilton/remote-agent/internal/server"
	"github.com/bhilton/remote-agent/internal/state"
	"github.com/bhilton/remote-agent/internal/tracker"
)

const (
	// shutdownTimeout is how long requests in flight get to finish when the
	// agent is asked to stop.
	shutdownTimeout = 5 * time.Second
	// maxSweepInterval is the longest pause between two passes that remove
	// processes past the age limit.
	maxSweepInterval = time.Hour
	// minSweepInterval is the shortest pause. An age limit of seconds is
	// only ever set by a test.
	minSweepInterval = time.Second
)

// Options are the values the command line passes to Run.
type Options struct {
	// ConfigPath names the configuration file. It may be empty in developer
	// mode.
	ConfigPath string
	// Dev turns developer mode on.
	Dev bool
	// Stderr receives a copy of the log in developer mode.
	Stderr io.Writer
}

// Keep the lock reachable until process exit. Handlers, the age sweep and
// runner reaping can still touch records after Run returns (ADR 0049).
var unlockState func()

// Run serves the API until ctx is cancelled. Call it once per process.
// It returns an error when the agent could not start or stopped for a
// reason other than cancellation.
//
// An error from before the log is open is only returned: the caller prints
// it to stderr, the one place that exists before the state location is known
// (ADR 0020).
func Run(ctx context.Context, opts Options) error {
	// Truncated to whole milliseconds so that the value reads the same in
	// listen.json, in GET /v1/agent and in the log.
	started := time.Now().UTC().Truncate(time.Millisecond)

	cfg, unknown, err := config.Load(config.Options{Path: opts.ConfigPath, Dev: opts.Dev})
	if err != nil {
		return err
	}
	if !cfg.DeveloperMode {
		if _, err := loadTLS(cfg.TLS); err != nil {
			return err
		}
	}
	layout := state.NewLayout(cfg.StateDir)
	if err := os.MkdirAll(layout.AgentDir(), state.DirMode); err != nil {
		return err
	}
	lockPath := layout.AgentLock()
	unlock, err := state.Lock(lockPath)
	if errors.Is(err, state.ErrLocked) {
		return fmt.Errorf("state location is already in use: %s", lockPath)
	}
	if err != nil {
		return fmt.Errorf("locking %s: %w", lockPath, err)
	}
	unlockState = unlock

	log, err := openLog(cfg, layout, opts.Stderr)
	if err != nil {
		return err
	}
	defer log.Close()

	logStart(log.Logger, cfg, opts.ConfigPath, unknown)
	if err := serve(ctx, log.Logger, cfg, layout, started); err != nil {
		log.Logger.Error("agent stopped with an error", "error", err.Error())
		return err
	}
	log.Logger.Info("agent stopped")
	return nil
}

func openLog(cfg *config.Config, layout state.Layout, stderr io.Writer) (*agentlog.Log, error) {
	opts := agentlog.Options{Dir: layout.LogDir(), Level: cfg.Log.Level}
	if cfg.DeveloperMode {
		opts.Stderr = stderr
	}
	return agentlog.Open(opts)
}

// logStart writes the first lines of the log: what is starting, and anything
// in the configuration that the operator should know about.
func logStart(log *slog.Logger, cfg *config.Config, configPath string, unknown []string) {
	log.Info("agent starting",
		"version", buildinfo.Version,
		"os", runtime.GOOS,
		"arch", runtime.GOARCH,
		"pid", os.Getpid(),
		"config", configPath,
		"state_dir", cfg.StateDir,
		"developer_mode", cfg.DeveloperMode,
	)
	if cfg.DeveloperMode {
		// Developer mode must be obvious when it is active (ADR 0002).
		log.Warn("developer mode: authentication and encryption are off", "developer_mode", true)
		if cfg.TLS != nil {
			log.Warn("developer mode: tls settings ignored")
		}
	}
	if cfg.ProcessContainment == "process_group" {
		log.Warn("process_group containment: descendants changing process groups may outlive a reported stop or exit and escape the leftover count")
	}
	for _, name := range unknown {
		log.Warn("unknown setting ignored", "setting", name)
	}
}

// onLoopback reports whether a bound address can be reached from this
// machine only. It looks at what was bound, not at the setting.
func onLoopback(address net.Addr) bool {
	tcp, ok := address.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// serve binds the address, announces it in listen.json and serves until ctx
// is cancelled.
//
// Before it serves, the agent settles what an earlier agent left behind and
// applies the age limit, so that the first answer about a process is already
// the right one.
func serve(ctx context.Context, log *slog.Logger, cfg *config.Config, layout state.Layout, started time.Time) error {
	bootID, bootMode := bootOf(log, cfg)
	instanceID := rand.Text()
	processes, err := newTracker(ctx, log, cfg, layout, bootID, instanceID)
	if err != nil {
		return err
	}
	processes.RemoveExpired(time.Now())
	if cfg.ProcessMaxAge > 0 {
		// A tenth of the limit keeps a process from staying much longer than
		// the limit says, whatever the limit is.
		interval := min(max(cfg.ProcessMaxAge/10, minSweepInterval), maxSweepInterval)
		go periodically(ctx, interval, func() { processes.RemoveExpired(time.Now()) })
	}
	// Released groups may empty long after their process records disappeared,
	// even when process expiry is disabled.
	stopRecovery := processes.StartRecovery(ctx)
	defer stopRecovery()
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}
	if !cfg.DeveloperMode {
		listener = tls.NewListener(listener, &tls.Config{
			SessionTicketsDisabled: true,
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
				return loadTLS(cfg.TLS)
			},
		})
	}
	description := server.AgentInfo{
		Version:                     buildinfo.Version,
		OS:                          runtime.GOOS,
		Arch:                        runtime.GOARCH,
		InstanceID:                  instanceID,
		StartedAt:                   started,
		DeveloperMode:               cfg.DeveloperMode,
		RequestIndexComplete:        processes.RequestIndexComplete(),
		ProcessContainment:          cfg.ProcessContainment,
		ProcessContainmentAvailable: processes.ContainmentAvailable(),
		BootID:                      bootID,
		BootMode:                    bootMode,
		StateDir:                    absoluteDirectory(cfg.StateDir),
		TempDir:                     absoluteDirectory(os.TempDir()),
	}
	cwd, _ := os.Getwd()
	description.Cwd = absoluteDirectory(cwd)
	platformContext(&description)
	handler := server.NewHandler(description, processes, log)
	if cfg.DeveloperMode && onLoopback(listener.Addr()) {
		// Without authentication, a page in a browser on this machine is
		// kept out by the name it addresses the agent with (ADR 0034).
		handler = server.LoopbackHostOnly(handler, log)
	}
	srv := server.NewServer(handler, log, cfg.IdleTimeout)
	// Every request ends when the agent is asked to stop. Without this a
	// request that waits for a process, or follows its output, would hold
	// the agent until the shutdown timeout.
	srv.BaseContext = func(net.Listener) context.Context { return ctx }
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()

	// The file is written only now that connections are accepted, because a
	// reader connects as soon as it sees the file (ADR 0022).
	address := listener.Addr().String()
	info := state.ListenInfo{Address: address, PID: os.Getpid(), StartedAt: started}
	if err := state.WriteListenFile(layout, info); err != nil {
		_ = srv.Close()
		return err
	}
	log.Info("serving", "address", address)

	select {
	case err := <-failed:
		return fmt.Errorf("serve on %s: %w", address, err)
	case <-ctx.Done():
		log.Info("stop requested")
		return shutdown(srv)
	}
}

// bootOf returns the boot identity and the boot mode that the agent reports
// and works with (ADR 0023).
//
// An agent that cannot read the boot identity still serves, with an empty
// one. It then cannot tell a restart of the system from a restart of its
// own; unfinished processes still get the right outcome, because that
// depends on whether their runners are alive, and only the reason is less
// exact.
func bootOf(log *slog.Logger, cfg *config.Config) (id, mode string) {
	mode = cfg.BootMode
	if mode == "" {
		mode = boot.DetectedMode()
	}
	id = cfg.Developer.BootID
	if id != "" {
		log.Warn("developer mode: the boot identity is taken from the configuration file", "boot_id", id)
	} else {
		var err error
		if id, err = boot.ID(); err != nil {
			log.Error("the boot identity cannot be read; a restart of the system will be reported as a lost runner", "error", err.Error())
		}
	}
	log.Info("boot", "boot_id", id, "boot_mode", mode)
	return id, mode
}

func periodically(ctx context.Context, interval time.Duration, run func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

// newTracker returns the tracker for the processes in the state location.
// Runners are started from the binary that is running now.
func newTracker(ctx context.Context, log *slog.Logger, cfg *config.Config, layout state.Layout, bootID, instanceID string) (*tracker.Tracker, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("finding the agent's own binary: %w", err)
	}
	containment := cfg.ProcessContainment
	checkErr := runner.CheckContainment(ctx, executable, containment)
	if checkErr != nil {
		log.Error("process containment unavailable, new commands disabled until repair and restart", "process_containment", containment, "error", checkErr.Error())
	}
	processes, err := tracker.New(tracker.Options{
		InstanceID:           instanceID,
		ContainmentAvailable: checkErr == nil,
		Store:                process.NewStore(layout.ProcessesDir()),
		Log:                  log,
		RunnerCommand: func(dir process.Dir) *exec.Cmd {
			return runner.Command(executable, dir, containment)
		},
		BootID: bootID,
		MaxAge: cfg.ProcessMaxAge,
	})
	if err != nil {
		return nil, fmt.Errorf("reading the process records: %w", err)
	}
	return processes, nil
}

// shutdown stops accepting connections and waits a short time for requests in
// flight.
func shutdown(srv *http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("shutdown: %w", err)
	}
	// Past the deadline the remaining connections are closed. The agent was
	// asked to stop, and it must not hang on a client that never finishes.
	return srv.Close()
}

// Abs would turn an unavailable directory into the working directory.
func absoluteDirectory(dir string) string {
	if dir == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		path, err := filepath.Abs(dir)
		if err != nil {
			return ""
		}
		return path
	}
	if !filepath.IsAbs(dir) {
		cwd, err := os.Getwd()
		if err != nil {
			return ""
		}
		// PWD itself may name a symlink. Join would discard .. too early.
		dir = strings.TrimSuffix(cwd, "/") + "/" + dir
	}
	// Unix follows symlinks before applying .., while the file API cleans
	// paths first. Resolve only ambiguous paths so a missing temporary
	// directory can still be reported.
	if !strings.Contains(dir+"/", "/../") {
		return filepath.Clean(dir)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	return resolved
}
