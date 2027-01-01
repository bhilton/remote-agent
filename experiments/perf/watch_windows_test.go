package main

import (
	"fmt"
	"golang.org/x/sys/windows"
)

func pin(pid int) (func() error, error) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	if s, e := windows.WaitForSingleObject(h, 0); e != nil || s != uint32(windows.WAIT_TIMEOUT) {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("not running: %d %v", s, e)
	}
	return func() error {
		defer windows.CloseHandle(h)
		if s, e := windows.WaitForSingleObject(h, 90000); e != nil || s != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("wait: %d %v", s, e)
		}
		return nil
	}, nil
}
