//go:build windows

package main

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Go's Windows monotonic clock can return the same tick before and after
// reading credentials. Use the performance counter for all three TLS intervals.
type tlsInstant int64

var (
	kernel             = windows.NewLazySystemDLL("kernel32.dll")
	performanceCounter = kernel.NewProc("QueryPerformanceCounter")
	ticksPerSecond     = readPerformanceValue(kernel.NewProc("QueryPerformanceFrequency"))
)

func readPerformanceValue(proc *windows.LazyProc) int64 {
	var value int64
	ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&value)))
	if ok == 0 {
		return -1
	}
	return value
}

func tlsNow() tlsInstant {
	return tlsInstant(readPerformanceValue(performanceCounter))
}

func (start tlsInstant) elapsed() time.Duration {
	end := tlsNow()
	if start < 0 || end <= start || ticksPerSecond <= 0 {
		return 0 // The caller rejects nonpositive samples.
	}
	// Scale the difference in floating point to avoid integer overflow.
	return time.Duration(float64(end-start) * float64(time.Second) / float64(ticksPerSecond))
}
