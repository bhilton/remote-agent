package boot

import (
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// timeOfDay is SYSTEM_TIMEOFDAY_INFORMATION, which golang.org/x/sys does not
// define. Times are in units of 100 nanoseconds.
type timeOfDay struct {
	// BootTime is when the system started, by the clock as it is set now.
	BootTime int64
	// CurrentTime is the clock.
	CurrentTime  int64
	TimeZoneBias int64
	TimeZoneID   uint32
	Reserved     uint32
	// BootTimeBias is the sum of every step the clock has made since the
	// system started.
	BootTimeBias  uint64
	SleepTimeBias uint64
}

// readTimeOfDay asks the kernel for the values it keeps about its clock.
func readTimeOfDay() (timeOfDay, error) {
	var info timeOfDay
	err := windows.NtQuerySystemInformation(windows.SystemTimeOfDayInformation,
		unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil)
	return info, err
}

// originalBootTime returns the boot time as the kernel first recorded it.
//
// Whenever the clock is set, the kernel moves its boot time by the size of
// the step, so that the uptime stays right, and adds the step to the bias.
// The boot time alone therefore changes with the clock, and the difference
// of the two does not. That difference is what ADR 0023 asks for: a value
// that the kernel stored at boot, not one computed from the clock and the
// uptime. The test that sets the clock shows it.
func (t timeOfDay) originalBootTime() int64 {
	return t.BootTime - int64(t.BootTimeBias)
}

func kernelSession() (string, error) {
	info, err := readTimeOfDay()
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(info.originalBootTime(), 10), nil
}

// getSystemMetrics is not among the functions that golang.org/x/sys wraps.
var getSystemMetrics = windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")

// smCleanBoot is the metric that tells how the system was started: 0 for a
// normal boot, 1 for safe mode and 2 for safe mode with networking.
const smCleanBoot = 67

func safeMode() bool {
	// The call cannot fail; a metric that does not exist is reported as 0.
	how, _, _ := getSystemMetrics.Call(smCleanBoot)
	return how != 0
}
