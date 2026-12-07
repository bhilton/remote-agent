//go:build windows

package runner

import (
	"testing"

	"golang.org/x/sys/windows"
)

// crashCode is an exit code as a crash reports it: an access violation.
const crashCode = 0xC0000005

// dieAbnormally ends the process with the exit code of a crash.
func dieAbnormally() {
	_ = windows.TerminateProcess(windows.CurrentProcess(), crashCode)
	select {}
}

// Windows exit codes are unsigned. One above the signed range, which every
// crash has, must not come out negative.
func TestRunReportsALargeExitCodeUnsigned(t *testing.T) {
	p, _ := ran(t, standIn("out:before;die"))
	requireExited(t, p, crashCode)
}
