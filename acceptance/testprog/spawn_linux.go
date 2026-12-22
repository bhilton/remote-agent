package main

import "syscall"

func spawnAttrs(name string) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: name == "spawn-group", Setsid: name == "spawn-session"}
}
