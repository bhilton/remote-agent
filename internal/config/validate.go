package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/bhilton/remote-agent/internal/boot"
)

// loopbackHost is the developer mode default. The IPv4 loopback address
// exists on every supported system, including ones with IPv6 turned off.
const loopbackHost = "127.0.0.1"

// listenAddress returns the validated address to serve on.
func listenAddress(setting *string, dev, allowNonLoopback bool) (string, error) {
	if setting == nil {
		if dev {
			return net.JoinHostPort(loopbackHost, DefaultPort), nil
		}
		return net.JoinHostPort("", DefaultPort), nil
	}
	host, err := splitListen(*setting)
	if err != nil {
		return "", fmt.Errorf("listen: %w", err)
	}
	if dev && !allowNonLoopback && !isLoopback(host) {
		return "", fmt.Errorf(
			"listen: %q is not a loopback address; developer mode serves without authentication, "+
				"so it needs developer.allow_non_loopback to listen there", *setting)
	}
	return *setting, nil
}

// splitListen checks the form "ip:port" or ":port" and returns the host part.
//
// A host name is not accepted. What it resolves to can change between the
// check and the bind, and the loopback rule of developer mode must not depend
// on a resolver.
func splitListen(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf(`%q must have the form "address:port"`, address)
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || strconv.FormatUint(n, 10) != port {
		return "", fmt.Errorf("port %q must be a number from 0 to 65535", port)
	}
	if host == "" {
		return "", nil
	}
	if _, err := netip.ParseAddr(host); err != nil {
		return "", fmt.Errorf("%q must be an IP address, for example 127.0.0.1 or [::1]; host names are not accepted", host)
	}
	return host, nil
}

// isLoopback reports whether host is a loopback IP address. An empty host
// means every interface, which is not loopback.
func isLoopback(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	// Unmap so that the IPv4 loopback written as an IPv6 address
	// (::ffff:127.0.0.1) is recognised too.
	return addr.Unmap().IsLoopback()
}

// logLevels maps the values of log.level to slog levels.
var logLevels = map[string]slog.Level{
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

// maxLogFileMB keeps the size limit in bytes within an int64.
const maxLogFileMB = math.MaxInt64 >> 20

// logSettingsOf returns the validated log settings.
func logSettingsOf(settings *logFileSettings) (Log, error) {
	log := Log{Level: slog.LevelInfo, MaxFileMB: DefaultLogMaxFileMB, MaxFiles: DefaultLogMaxFiles}
	if settings == nil {
		return log, nil
	}
	if settings.level != nil {
		level, ok := logLevels[*settings.level]
		if !ok {
			return Log{}, fmt.Errorf(`log.level: %q must be one of "debug", "info", "warn" or "error"`, *settings.level)
		}
		log.Level = level
	}
	if settings.maxFileMB != nil {
		if *settings.maxFileMB < 1 || int64(*settings.maxFileMB) > maxLogFileMB {
			return Log{}, fmt.Errorf("log.max_file_mb: must be from 1 to %d", int64(maxLogFileMB))
		}
		log.MaxFileMB = *settings.maxFileMB
	}
	if settings.maxFiles != nil {
		if *settings.maxFiles < 1 {
			return Log{}, errors.New("log.max_files: must be at least 1")
		}
		log.MaxFiles = *settings.maxFiles
	}
	return log, nil
}

// bootModes are the values of boot_mode (ADR 0023).
var bootModes = []string{boot.ModeNormal, boot.ModeSafe, boot.ModeRecovery}

// bootModeOf returns the boot mode that the file names, or the empty string
// when it names none and the agent detects it.
func bootModeOf(setting *string) (string, error) {
	if setting == nil {
		return "", nil
	}
	if !slices.Contains(bootModes, *setting) {
		return "", fmt.Errorf(`boot_mode: %q must be one of "normal", "safe" or "recovery"`, *setting)
	}
	return *setting, nil
}

// maxProcessMaxAgeSeconds keeps the age limit within what a duration holds.
const maxProcessMaxAgeSeconds = math.MaxInt64 / int64(time.Second)

// processMaxAgeOf returns the validated age limit for finished processes.
func processMaxAgeOf(settings *processesFileSettings) (time.Duration, error) {
	seconds := int64(DefaultProcessMaxAgeSeconds)
	if settings != nil && settings.maxAgeSeconds != nil {
		seconds = *settings.maxAgeSeconds
	}
	if seconds < 0 || seconds > maxProcessMaxAgeSeconds {
		return 0, fmt.Errorf("processes.max_age_seconds: must be from 0 to %d", int64(maxProcessMaxAgeSeconds))
	}
	return time.Duration(seconds) * time.Second, nil
}

// maxConnectionTimeoutSeconds is the largest limit on connections: a day is
// long enough for any link, and there is no value that turns a limit off
// (ADR 0035).
const maxConnectionTimeoutSeconds = 24 * 3600

// connectionsOf returns the validated limits on connections.
func connectionsOf(settings *connectionsFileSettings) (Connections, error) {
	limits := Connections{
		IdleTimeout:  DefaultIdleTimeoutSeconds * time.Second,
		StallTimeout: DefaultStallTimeoutSeconds * time.Second,
		MaxOpen:      DefaultMaxOpenConnections,
	}
	if settings == nil {
		return limits, nil
	}
	var err error
	if limits.IdleTimeout, err = connectionTimeout("connections.idle_timeout_seconds", settings.idleTimeoutSeconds, limits.IdleTimeout); err != nil {
		return Connections{}, err
	}
	if limits.StallTimeout, err = connectionTimeout("connections.stall_timeout_seconds", settings.stallTimeoutSeconds, limits.StallTimeout); err != nil {
		return Connections{}, err
	}
	if limits.MaxOpen, err = maxOpenConnections(settings.maxOpen); err != nil {
		return Connections{}, err
	}
	return limits, nil
}

// connectionTimeout returns the validated value of one limit on connections,
// or fallback when the file leaves it out.
func connectionTimeout(name string, seconds *int64, fallback time.Duration) (time.Duration, error) {
	if seconds == nil {
		return fallback, nil
	}
	if *seconds < 1 || *seconds > maxConnectionTimeoutSeconds {
		return 0, fmt.Errorf("%s: must be from 1 to %d", name, maxConnectionTimeoutSeconds)
	}
	return time.Duration(*seconds) * time.Second, nil
}

// maxOpenConnectionsLimit is the largest value of connections.max_open
// (ADR 0035). There is no value that turns the limit off.
const maxOpenConnectionsLimit = 65536

// maxOpenConnections returns the validated limit on open connections, or the
// default when the file leaves it out.
func maxOpenConnections(value *int64) (int, error) {
	if value == nil {
		return DefaultMaxOpenConnections, nil
	}
	if *value < 1 || *value > maxOpenConnectionsLimit {
		return 0, fmt.Errorf("connections.max_open: must be from 1 to %d", maxOpenConnectionsLimit)
	}
	return int(*value), nil
}
