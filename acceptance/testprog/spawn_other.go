//go:build !linux

package main

import "syscall"

func spawnAttrs(name string) *syscall.SysProcAttr {
	usage(name + " requires Linux")
	return nil
}
