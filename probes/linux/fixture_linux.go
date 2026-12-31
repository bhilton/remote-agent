// Command fixture models a workload executor, two operation owners, their
// tools and session-changing grandchildren. The observer lives outside them.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func spawn(role, group string, attr syscall.SysProcAttr) {
	if group != "" {
		must(os.Mkdir(group, 0755))
		fd, err := os.Open(group)
		must(err)
		defer fd.Close()
		attr.UseCgroupFD = true
		attr.CgroupFD = int(fd.Fd())
	}
	cmd := exec.Command(os.Args[0], role, os.Args[2], os.Args[3])
	cmd.SysProcAttr = &attr
	cmd.Stderr = os.Stderr
	must(cmd.Start())
	go cmd.Wait()
}

func main() {
	role, dir, mode := os.Args[1], os.Args[2], os.Args[3]
	signal.Ignore(syscall.SIGTERM)
	marker := filepath.Join(dir, role)
	switch role {
	case "executor":
		must(os.WriteFile(filepath.Join(dir, "runner"), fmt.Append(nil, os.Getppid()), 0600))
		spawn("ownerA", "", syscall.SysProcAttr{})
		spawn("ownerB", "", syscall.SysProcAttr{})
	case "ownerA", "ownerB":
		op := role[len(role)-1:]
		group := ""
		if mode == "cgroup" {
			data, err := os.ReadFile("/proc/self/cgroup")
			must(err)
			parent, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "0::")
			if !ok || !strings.HasPrefix(filepath.Base(parent), "command-") {
				panic("missing private command cgroup")
			}
			group = filepath.Join("/sys/fs/cgroup", parent, op)
		}
		spawn("tool"+op, group, syscall.SysProcAttr{Setpgid: true})
	case "toolA", "toolB":
		spawn("child"+role[len(role)-1:], "", syscall.SysProcAttr{Setsid: true})
	}
	tmp := marker + ".tmp"
	must(os.WriteFile(tmp, fmt.Append(nil, os.Getpid()), 0600))
	must(os.Rename(tmp, marker))
	// A fresh request after each failure establishes liveness independently
	// of process listings, which can still contain exited processes.
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if err := os.Rename(marker+".ping", marker+".pong"); err != nil && !os.IsNotExist(err) {
			panic(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
