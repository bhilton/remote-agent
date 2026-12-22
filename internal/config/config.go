// Package config loads the agent's settings from the one JSON file named on
// the command line (ADR 0019).
//
// The file is read once, at start. Every relative path in it is resolved
// against the directory that holds the file. An invalid value is an error; a
// setting the agent does not know is reported as a warning, so that a file
// written for a newer version does not stop an older one from starting.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Defaults for settings that the file leaves out.
const (
	// DefaultPort is the port the agent serves on.
	DefaultPort = "8443"
	// DefaultProcessMaxAgeSeconds is how long the records of a finished
	// process are kept: thirty days.
	DefaultProcessMaxAgeSeconds = 30 * 24 * 3600
	// DefaultIdleTimeoutSeconds is how long a connection with no request in
	// progress stays open (ADR 0042).
	DefaultIdleTimeoutSeconds = 120
	// devStateDirName is the developer mode state location, under the
	// operating system's temporary directory.
	devStateDirName = "remote-agent-dev"
)

// Options are the values that come from the command line.
type Options struct {
	// Path names the configuration file. It may be empty in developer mode.
	Path string
	// Dev is true when the agent was started with --dev.
	Dev bool
}

// Config is the validated configuration with every default applied.
type Config struct {
	// DeveloperMode is true when authentication and encryption are off.
	DeveloperMode bool
	// Listen is the address and port to serve on, as "ip:port" or ":port".
	Listen string
	// StateDir is the absolute path of the state location (ADR 0010).
	StateDir string
	// TLS names the credential files. In developer mode its presence only triggers a warning.
	TLS *TLS
	// Log holds the settings of the agent's own log (ADR 0020).
	Log Log
	// BootMode is the boot mode the file names, or empty when the agent is
	// to detect it (ADR 0023).
	BootMode string
	// ProcessContainment selects how runners contain new commands (ADR 0051).
	ProcessContainment string
	// ProcessMaxAge is how long the records and the captured output of a
	// finished process are kept (OPS-6). Zero keeps them until a client
	// removes them.
	ProcessMaxAge time.Duration
	// IdleTimeout is how long a connection with no request in progress
	// stays open (ADR 0042).
	IdleTimeout time.Duration
	// Developer holds the settings that exist only in developer mode.
	Developer Developer
}

// TLS holds the absolute paths to the agent identity and trusted client CAs.
type TLS struct {
	Certificate string
	PrivateKey  string
	ClientCA    string
}

// Log holds the settings of the agent's own log.
type Log struct {
	// Level is the lowest level that is written.
	Level slog.Level
}

// Developer holds the settings that exist only in developer mode.
type Developer struct {
	// AllowNonLoopback lets a developer mode agent listen on an address
	// other than the loopback address.
	AllowNonLoopback bool
	// BootID replaces the boot identity that the agent reads from the
	// operating system, so that the acceptance suite can make an agent
	// believe the system was restarted (ADR 0023). Empty means the real one.
	BootID string
}

// Load reads and validates the configuration. It returns the names of the
// settings it did not recognise, for the caller to log as warnings once the
// log is open.
func Load(opts Options) (*Config, []string, error) {
	settings, baseDir, err := readSettings(opts)
	if err != nil {
		return nil, nil, err
	}
	if err := checkMode(settings, opts.Dev); err != nil {
		return nil, nil, err
	}
	cfg, err := build(settings, baseDir, opts.Dev)
	if err != nil {
		return nil, nil, err
	}
	return cfg, settings.unknown, nil
}

// readSettings returns the settings in the file and the directory that
// relative paths are resolved against. With no file, both are empty.
func readSettings(opts Options) (*fileSettings, string, error) {
	if opts.Path == "" {
		if !opts.Dev {
			return nil, "", errors.New("--config is required unless --dev is given")
		}
		return &fileSettings{}, "", nil
	}
	path, err := filepath.Abs(opts.Path)
	if err != nil {
		return nil, "", fmt.Errorf("configuration file %s: %w", opts.Path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("configuration file: %w", err)
	}
	settings, err := parseSettings(data)
	if err != nil {
		return nil, "", fmt.Errorf("configuration file %s: %w", path, err)
	}
	return settings, filepath.Dir(path), nil
}

// checkMode enforces the rules that tie the file to the security mode.
func checkMode(settings *fileSettings, dev bool) error {
	if dev {
		return nil
	}
	// A provisioned file must not be able to carry developer settings into a
	// secure agent, so their presence is an error and not a warning.
	if settings.developer != nil {
		return errors.New(`the "developer" settings are only allowed with --dev`)
	}
	if settings.tls == nil {
		return errors.New("tls: mutual TLS is not configured")
	}
	return nil
}

// build applies defaults, resolves paths and validates every value.
func build(settings *fileSettings, baseDir string, dev bool) (*Config, error) {
	cfg := &Config{DeveloperMode: dev}
	if settings.developer != nil {
		cfg.Developer = Developer{AllowNonLoopback: settings.developer.allowNonLoopback}
		if settings.developer.bootID != nil {
			if *settings.developer.bootID == "" {
				return nil, errors.New("developer.boot_id: must not be empty")
			}
			cfg.Developer.BootID = *settings.developer.bootID
		}
	}
	var err error
	if cfg.TLS, err = tlsSettingsOf(settings.tls, baseDir, dev); err != nil {
		return nil, err
	}
	if cfg.Listen, err = listenAddress(settings.listen, dev, cfg.Developer.AllowNonLoopback); err != nil {
		return nil, err
	}
	if cfg.StateDir, err = stateDir(settings.stateDir, baseDir, dev); err != nil {
		return nil, err
	}
	if cfg.Log, err = logSettingsOf(settings.log); err != nil {
		return nil, err
	}
	if cfg.BootMode, err = bootModeOf(settings.bootMode); err != nil {
		return nil, err
	}
	if cfg.ProcessContainment, err = processContainmentOf(settings.processes, dev); err != nil {
		return nil, err
	}
	if cfg.ProcessMaxAge, err = processMaxAgeOf(settings.processes); err != nil {
		return nil, err
	}
	if cfg.IdleTimeout, err = idleTimeoutOf(settings.connections); err != nil {
		return nil, err
	}
	return cfg, nil
}

// stateDir returns the absolute state location.
func stateDir(setting *string, baseDir string, dev bool) (string, error) {
	if setting == nil {
		if !dev {
			return "", errors.New("state_dir: is required")
		}
		return filepath.Join(os.TempDir(), devStateDirName), nil
	}
	if *setting == "" {
		return "", errors.New("state_dir: must not be empty")
	}
	return resolvePath(baseDir, *setting), nil
}

func tlsSettingsOf(settings *tlsFileSettings, baseDir string, dev bool) (*TLS, error) {
	if settings == nil {
		return nil, nil
	}
	if dev {
		// Keep the object's presence for the warning without resolving its paths.
		return &TLS{}, nil
	}
	var paths TLS
	var err error
	if paths.Certificate, err = credentialPath("tls.certificate", settings.certificate, baseDir); err != nil {
		return nil, err
	}
	if paths.PrivateKey, err = credentialPath("tls.private_key", settings.privateKey, baseDir); err != nil {
		return nil, err
	}
	if paths.ClientCA, err = credentialPath("tls.client_ca", settings.clientCA, baseDir); err != nil {
		return nil, err
	}
	return &paths, nil
}

func credentialPath(name string, setting *string, baseDir string) (string, error) {
	if setting == nil || *setting == "" {
		return "", fmt.Errorf("%s: a nonempty path is required", name)
	}
	return resolvePath(baseDir, *setting), nil
}

func resolvePath(baseDir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(baseDir, path)
}
