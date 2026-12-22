package config

import (
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"runtime"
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

// logSettingsOf returns the validated log settings.
func logSettingsOf(settings *logFileSettings) (Log, error) {
	if settings == nil || settings.level == nil {
		return Log{Level: slog.LevelInfo}, nil
	}
	level, ok := logLevels[*settings.level]
	if !ok {
		return Log{}, fmt.Errorf(`log.level: %q must be one of "debug", "info", "warn" or "error"`, *settings.level)
	}
	return Log{Level: level}, nil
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

func processContainmentOf(settings *processesFileSettings, dev bool) (string, error) {
	if settings != nil && settings.containment != nil {
		if runtime.GOOS != "linux" {
			return "", fmt.Errorf("processes.containment: only supported on Linux")
		}
		value := *settings.containment
		if value != "cgroup" && value != "process_group" {
			return "", fmt.Errorf(`processes.containment: %q must be "cgroup" or "process_group"`, value)
		}
		return value, nil
	}
	if runtime.GOOS == "windows" {
		return "job_object", nil
	}
	if runtime.GOOS == "linux" && !dev {
		return "cgroup", nil
	}
	return "process_group", nil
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

// maxIdleTimeoutSeconds is the largest idle limit: a day is long enough for
// any client, and there is no value that turns the limit off (ADR 0042).
const maxIdleTimeoutSeconds = 24 * 3600

// idleTimeoutOf returns the validated idle limit of a connection.
func idleTimeoutOf(settings *connectionsFileSettings) (time.Duration, error) {
	seconds := int64(DefaultIdleTimeoutSeconds)
	if settings != nil && settings.idleTimeoutSeconds != nil {
		seconds = *settings.idleTimeoutSeconds
	}
	if seconds < 1 || seconds > maxIdleTimeoutSeconds {
		return 0, fmt.Errorf("connections.idle_timeout_seconds: must be from 1 to %d", maxIdleTimeoutSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}
