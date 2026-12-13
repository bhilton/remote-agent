//go:build windows

package main

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

// Layout of PROCESS_MEMORY_COUNTERS, including the six trailing quota
// and pagefile fields required by GetProcessMemoryInfo.
type memoryCounters struct {
	size, pageFaults           uint32
	peakWorkingSet, workingSet uintptr
	_                          [6]uintptr
}

func readCounters(pid int) (counters, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return counters{}, err
	}
	defer windows.CloseHandle(handle)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return counters{}, err
	}
	var memory memoryCounters
	memory.size = uint32(unsafe.Sizeof(memory))
	ok, _, err := getProcessMemoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&memory)), uintptr(memory.size))
	if ok == 0 {
		return counters{}, err
	}
	return counters{cpuTime(kernel) + cpuTime(user), int64(memory.workingSet)}, nil
}

// Filetime.Nanoseconds assumes a calendar date. CPU times are durations.
func cpuTime(t windows.Filetime) time.Duration {
	return (time.Duration(t.HighDateTime)<<32 | time.Duration(t.LowDateTime)) * 100 * time.Nanosecond
}
