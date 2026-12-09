//go:build linux

package main

import (
	"os"
	"strings"
)

// describeEnvironment collects what a reader needs to judge whether the
// results carry over to another machine.
func describeEnvironment() environment {
	var facts [][2]string
	add := func(name, value string) {
		if value != "" {
			facts = append(facts, [2]string{name, value})
		}
	}
	add("Operating system", osRelease())
	add("Kernel", firstLine("uname", "-r"))
	add("systemd", firstLine("systemctl", "--version"))
	add("Control group file system", firstLine("stat", "--file-system", "--format=%T", "/sys/fs/cgroup"))
	// The program exits with a failure when it finds no virtualization,
	// and still prints "none".
	add("Virtualization", firstLine("systemd-detect-virt"))
	// The defaults that decide how long a stop may take and when systemd
	// gives up restarting a unit. A distribution can change them.
	for _, name := range []string{
		"DefaultTimeoutStopUSec", "DefaultRestartUSec",
		"DefaultStartLimitBurst", "DefaultStartLimitIntervalUSec",
	} {
		add("`"+name+"`", firstLine("systemctl", "show", "--property="+name, "--value"))
	}
	return environment{Facts: facts}
}

// firstLine runs a program and returns the first line it printed, whether
// or not it reported success.
func firstLine(name string, args ...string) string {
	output, _ := command(name, args...)
	line, _, _ := strings.Cut(output, "\n")
	return strings.TrimSpace(line)
}

// osRelease returns the name of the distribution and its version.
func osRelease() string {
	content, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	return strings.Trim(parseProperties(string(content))["PRETTY_NAME"], `"`)
}
