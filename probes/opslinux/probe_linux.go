// Command probe measures operation containment for a cooperative test plugin.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	cg "github.com/bhilton/remote-agent/internal/cgroup"
)

var dir, mode, role string

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func path(name string) string { return filepath.Join(dir, name) }
func mark(name string, v any) {
	tmp := path(name + ".tmp")
	must(os.WriteFile(tmp, fmt.Append(nil, v), 0600))
	must(os.Rename(tmp, path(name)))
}
func exists(name string) bool { _, err := os.Stat(path(name)); return err == nil }
func until(limit time.Duration, done func() bool) bool {
	end := time.Now().Add(limit)
	for !done() {
		if time.Now().After(end) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}
func await(name string) {
	if !until(10*time.Second, func() bool { return exists(name) }) {
		panic("waiting for " + name)
	}
}
func current() string        { p, e := cg.ProcessPath(os.Getpid()); must(e); return p }
func open(p string) *os.File { f, e := os.Open(p); must(e); return f }
func empty(group string) bool {
	raw, err := os.ReadFile(filepath.Join(group, "cgroup.events"))
	must(err)
	populated, err := cg.Populated(raw)
	must(err)
	return !populated
}
func force(f *os.File) {
	must(cg.Kill(f))
	if !until(3*time.Second, func() bool { return empty(f.Name()) }) {
		panic("still populated")
	}
}
func start(cmd *exec.Cmd, g *os.File) error {
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(g.Fd()), Setpgid: true}
	return cmd.Start()
}
func helper(r string) *exec.Cmd { return exec.Command(os.Args[0], dir, mode, r) }

// Stage a local fixture so the handoff depends only on files left by prepare.
func prepare() {
	home := filepath.Dir(os.Args[0])
	source, err := os.ReadFile(filepath.Join(home, "plugin.py"))
	must(err)
	must(os.WriteFile(path("plugin.py"), source, 0600))
	must(os.WriteFile(path("pyproject.toml"), []byte(`[project]
name = "probe"
version = "0.0.0"
requires-python = ">=3.12"
dependencies = []
`), 0600))
	cmd := exec.Command(filepath.Join(home, "uv"), "sync", "--offline", "--no-cache", "--no-python-downloads", "--python", "/usr/bin/python3")
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	must(cmd.Run())
	mark("prepared", current())
}
func run() {
	base := filepath.Join(current(), fmt.Sprintf("trial-%d", os.Getpid()))
	must(os.Mkdir(base, 0755))
	group := open(base)
	defer group.Close()
	for _, op := range []string{"A", "B", "C"} {
		must(os.Mkdir(filepath.Join(base, op), 0755))
	}
	// Retain an independent reference for the optional selective recovery case.
	a := open(filepath.Join(base, "A"))
	defer a.Close()
	plugin := exec.Command(path(".venv/bin/python"), "-B", path("plugin.py"), os.Args[0], dir, mode)
	must(start(plugin, group))
	mark("run", os.Getpid())
	finished := make(chan error, 1)
	go func() { finished <- plugin.Wait() }()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	var failed bool
loop:
	for {
		select {
		case err := <-finished:
			failed = err != nil
			break loop
		case <-timer.C:
			failed = true
			break loop
		case <-time.After(10 * time.Millisecond):
			if mode == "recover" && exists("recover") && !exists("recovered") {
				force(a)
				must(os.Remove(a.Name()))
				mark("recovered", "yes")
			}
		}
	}
	if !empty(base) {
		force(group)
	}
	for _, op := range []string{"A", "B", "C"} {
		if e := os.Remove(filepath.Join(base, op)); e != nil && !os.IsNotExist(e) {
			panic(e)
		}
	}
	must(os.Remove(base))
	mark("closed", failed)
	if failed {
		os.Exit(17)
	}
}
func operation(op string) {
	p := filepath.Join(current(), op)
	f := open(p)
	defer f.Close()
	if op == "A" && mode == "stale" {
		must(os.Remove(p))
	}
	cmd := helper("tool" + op)
	if err := start(cmd, f); err != nil {
		if mode != "stale" || op != "A" {
			panic(err)
		}
		mark("status", err.Error())
		os.Exit(18)
	}
	mark(role, os.Getpid())
	if op == "C" {
		must(cmd.Wait())
		if !until(2*time.Second, func() bool { return empty(p) }) {
			panic("C not empty")
		}
		must(os.Remove(p))
		mark("Cdone", true)
		return
	}
	if op == "B" {
		must(cmd.Wait())
		return
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// Arm only after the independent observer has pinned both trees.
	await("arm")
	begin := time.Now()
	timer := time.NewTimer(350 * time.Millisecond)
	defer timer.Stop()
	reason := "duration"
	waited := false
	select {
	case <-timer.C:
	case <-exited:
		reason = "early"
		waited = true
	}
	elapsed := time.Since(begin).Milliseconds()
	must(cg.Terminate(f, p))
	forced := !until(250*time.Millisecond, func() bool { return empty(p) })
	if forced {
		force(f)
	}
	if !waited {
		<-exited
	}
	must(os.Remove(p))
	mark("status", fmt.Sprintf("%s %d %t %d", reason, cmd.ProcessState.ExitCode(), forced, elapsed))
}
func tool() {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGTERM)
	if role == "toolC" {
		mark(role, os.Getpid())
		return
	}
	if role == "toolA" || role == "toolB" {
		c := helper("child" + role[4:])
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		c.Stderr = os.Stderr
		must(c.Start())
		go c.Wait()
	}
	mark(role, os.Getpid())
	end := time.Now().Add(25 * time.Second)
	for time.Now().Before(end) {
		select {
		case <-ch:
			mark(role+".term", true)
			if role == "toolA" {
				if mode == "fork" {
					c := helper("late")
					c.Stderr = os.Stderr
					must(c.Start())
					await("late")
				}
				os.Exit(21)
			}
			if role == "childA" && mode == "cooperate" {
				return
			}
		case <-time.After(5 * time.Millisecond):
			if role == "toolA" && mode == "early" && exists("arm") {
				return
			}
			for _, s := range []string{"1", "2"} {
				if exists(role+".ping"+s) && !exists(role+".pong"+s) {
					mark(role+".pong"+s, true)
				}
			}
		}
	}
}
func main() {
	dir, mode, role = os.Args[1], os.Args[2], os.Args[3]
	switch role {
	case "prepare":
		prepare()
	case "run":
		run()
	case "execA", "execB", "execC":
		operation(role[4:])
	default:
		tool()
	}
}
