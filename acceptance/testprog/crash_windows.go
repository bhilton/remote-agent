package main

import "golang.org/x/sys/windows"

func crash() error {
	// An access violation exercises exit codes above the signed range.
	return windows.TerminateProcess(windows.CurrentProcess(), 0xC0000005)
}
