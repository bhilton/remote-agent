// Package boot identifies the running kernel session and reports the boot
// mode (ADR 0023).
//
// The agent compares the boot identity it reads at start with the one in the
// records of a process, to tell a reboot of the system from a restart of the
// agent alone. An identity is opaque: two of them are compared for equality
// and in no other way.
package boot

import (
	"fmt"
	"runtime"
)

// Boot modes.
const (
	// ModeNormal is an ordinary boot of the installed operating system.
	ModeNormal = "normal"
	// ModeSafe is a Windows safe-mode boot.
	ModeSafe = "safe"
	// ModeRecovery is a recovery environment. It is never detected; the
	// configuration file of such an environment says so.
	ModeRecovery = "recovery"
)

// ID returns the identity of the running kernel session. It is the same for
// every caller until the system is restarted, across sleep and hibernation,
// and when the clock is set.
//
// The identity starts with the name of the operating system, so that the
// identities of two operating systems that share a state location never
// match.
func ID() (string, error) {
	session, err := kernelSession()
	if err != nil {
		return "", fmt.Errorf("reading the boot identity: %w", err)
	}
	if session == "" {
		return "", fmt.Errorf("reading the boot identity: the operating system gave an empty value")
	}
	return runtime.GOOS + ":" + session, nil
}

// DetectedMode returns the boot mode as far as the operating system tells
// it: ModeSafe on Windows in safe mode, and ModeNormal everywhere else.
func DetectedMode() string {
	if safeMode() {
		return ModeSafe
	}
	return ModeNormal
}
