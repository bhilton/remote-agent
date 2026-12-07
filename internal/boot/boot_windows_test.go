package boot

import (
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// setClockVar must be set for the test that sets the system clock to run.
// The clock belongs to the whole machine, so the test must not run next to
// others that read it; hosted CI runs it in a step of its own.
const setClockVar = "REMOTE_AGENT_TEST_SET_CLOCK"

// clockStep is how far the test moves the clock. It is far more than the
// time the test takes, so that a boot time that follows the clock cannot be
// mistaken for one that does not.
const clockStep = 10 * time.Minute

// hundredNanoseconds is the unit of a Windows file time.
const hundredNanoseconds = 100 * time.Nanosecond

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	setSystemTime     = kernel32.NewProc("SetSystemTime")
	fileTimeToSysTime = kernel32.NewProc("FileTimeToSystemTime")
)

// moveClock sets the system clock to its current value plus step. Windows
// turns on the privilege this needs for the length of the call, if the
// account has it.
func moveClock(step time.Duration) error {
	var now windows.Filetime
	windows.GetSystemTimeAsFileTime(&now)
	// The file time is used as the number it is. Its Nanoseconds method
	// would count from another epoch.
	moved := int64(now.HighDateTime)<<32 + int64(now.LowDateTime) + int64(step/hundredNanoseconds)
	target := windows.Filetime{LowDateTime: uint32(moved), HighDateTime: uint32(moved >> 32)}
	var fields windows.Systemtime
	if ok, _, err := fileTimeToSysTime.Call(uintptr(unsafe.Pointer(&target)), uintptr(unsafe.Pointer(&fields))); ok == 0 {
		return err
	}
	if ok, _, err := setSystemTime.Call(uintptr(unsafe.Pointer(&fields))); ok == 0 {
		return err
	}
	return nil
}

// The boot identity must not change when the clock is set (ADR 0023): a
// change would make the agent take its own restart for a reboot and report
// every running process as interrupted. This is the measurement that Q45
// asked for.
func TestIDDoesNotChangeWhenTheClockIsSet(t *testing.T) {
	if os.Getenv(setClockVar) == "" {
		t.Skipf("sets the system clock; runs only when %s is set", setClockVar)
	}
	idBefore, err := ID()
	if err != nil {
		t.Fatal(err)
	}
	before, err := readTimeOfDay()
	if err != nil {
		t.Fatal(err)
	}
	if err := moveClock(clockStep); err != nil {
		t.Fatalf("setting the clock forward: %v", err)
	}
	during, readErr := readTimeOfDay()
	idDuring, idErr := ID()
	// The clock is put back before anything is judged.
	if err := moveClock(-clockStep); err != nil {
		t.Errorf("setting the clock back: %v", err)
	}
	if readErr != nil || idErr != nil {
		t.Fatalf("reading with the clock moved: %v, %v", readErr, idErr)
	}
	after, err := readTimeOfDay()
	if err != nil {
		t.Fatal(err)
	}
	idAfter, err := ID()
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("before:       boot time %d, bias %d, original boot time %d", before.BootTime, before.BootTimeBias, before.originalBootTime())
	t.Logf("clock moved:  boot time %d, bias %d, original boot time %d", during.BootTime, during.BootTimeBias, during.originalBootTime())
	t.Logf("clock back:   boot time %d, bias %d, original boot time %d", after.BootTime, after.BootTimeBias, after.originalBootTime())
	t.Logf("identities: %q, %q, %q", idBefore, idDuring, idAfter)

	// The control: the step did reach the kernel. Without it, an identity
	// that stayed the same would prove nothing.
	moved := time.Duration(during.CurrentTime-before.CurrentTime) * hundredNanoseconds
	if moved < clockStep-time.Minute || moved > clockStep+time.Minute {
		t.Fatalf("the clock moved by %s, want about %s", moved, clockStep)
	}
	followed := time.Duration(during.BootTime-before.BootTime) * hundredNanoseconds
	t.Logf("the kernel's boot time followed the clock by %s of %s", followed, moved)
	if during.originalBootTime() != before.originalBootTime() || after.originalBootTime() != before.originalBootTime() {
		t.Errorf("the original boot time changed with the clock: %d, %d, %d",
			before.originalBootTime(), during.originalBootTime(), after.originalBootTime())
	}
	if idDuring != idBefore || idAfter != idBefore {
		t.Errorf("the boot identity changed with the clock: %q, %q, %q", idBefore, idDuring, idAfter)
	}
}
