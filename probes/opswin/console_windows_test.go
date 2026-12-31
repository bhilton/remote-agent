// Package opswin compares nested job termination with console break delivery.
package opswin

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var kernel = windows.NewLazySystemDLL("kernel32.dll")

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func mark(dir, name, data string) {
	path := filepath.Join(dir, name)
	must(os.WriteFile(path+".tmp", []byte(data), 0600))
	must(os.Rename(path+".tmp", path))
}

func await(dir, name string) string {
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(filepath.Join(dir, "failure")); err == nil {
			panic(string(data))
		}
		if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			return string(data)
		}
	}
	panic("timeout waiting for " + name)
}

func job() windows.Handle {
	h, err := windows.CreateJobObject(nil, nil)
	must(err)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if ok, _, err := kernel.NewProc("SetInformationJobObject").Call(uintptr(h), windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		panic(err)
	}
	return h
}

func force(h windows.Handle) {
	must(windows.TerminateJobObject(h, 77))
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION has four times and four counters.
		var info struct {
			Times                             [4]int64
			Faults, Total, Active, Terminated uint32
		}
		if ok, _, err := kernel.NewProc("QueryInformationJobObject").Call(uintptr(h), windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0); ok == 0 {
			panic(err)
		}
		if info.Active == 0 {
			return
		}
	}
	panic("job still populated")
}

// No child inherits job handles. Place the coordinator and tools in their
// respective jobs at creation so an interrupted launch stays contained.
func launch(dir, role, mode string, target windows.Handle) {
	exe, err := os.Executable()
	must(err)
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "probe", dir, role, mode}))
	must(err)
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup.StartupInfo))
	var flags uint32
	if role == "outer" || ((role == "ownerA" || role == "ownerB") && (mode == "private" || mode == "outer-break")) {
		flags |= windows.CREATE_NO_WINDOW
	}
	if target != 0 {
		attrs, err := windows.NewProcThreadAttributeList(1)
		must(err)
		defer attrs.Delete()
		const jobList = 0x2000d
		must(attrs.Update(jobList, unsafe.Pointer(&target), unsafe.Sizeof(target)))
		startup.ProcThreadAttributeList = attrs.List()
		startup.Cb = uint32(unsafe.Sizeof(startup))
		flags |= windows.EXTENDED_STARTUPINFO_PRESENT
	}
	var p windows.ProcessInformation
	must(windows.CreateProcess(nil, line, nil, nil, false, flags, nil, nil, &startup.StartupInfo, &p))
	must(windows.CloseHandle(p.Thread))
	must(windows.CloseHandle(p.Process))
}

func pid(dir, role string) uint32 {
	n, err := strconv.ParseUint(await(dir, role), 10, 32)
	must(err)
	return uint32(n)
}

func member(dir, role string, h windows.Handle) windows.Handle {
	p, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_INFORMATION, false, pid(dir, role))
	must(err)
	var inside uint32
	if ok, _, err := kernel.NewProc("IsProcessInJob").Call(uintptr(p), uintptr(h), uintptr(unsafe.Pointer(&inside))); ok == 0 {
		panic(err)
	}
	if inside == 0 {
		panic(role + " outside job")
	}
	return p
}

var a = []string{"ownerA", "toolA", "childA"}
var b = []string{"ownerB", "toolB", "childB"}
var all = slices.Concat([]string{"outer"}, a, b)

// Only broadcast after verifying that every console member belongs to this
// fixture. A mistakenly inherited CI console must never receive the event.
func broadcast(dir string, roles []string) {
	var ids [32]uint32
	n, _, err := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	if n == 0 {
		panic(err)
	}
	if int(n) != len(roles) {
		panic(fmt.Sprintf("console members %d, expected %v", n, roles))
	}
	for _, role := range roles {
		if !slices.Contains(ids[:n], pid(dir, role)) {
			panic("missing console member " + role)
		}
	}
	must(windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0))
}

// TestMain runs the coordinator, operation owners and both generations of tools.
func TestMain(m *testing.M) {
	if len(os.Args) != 5 || os.Args[1] != "probe" {
		os.Exit(m.Run())
	}
	dir, role, mode := os.Args[2], os.Args[3], os.Args[4]
	defer func() {
		if err := recover(); err != nil {
			mark(dir, "failure", fmt.Sprintf("%s: %v", role, err))
			os.Exit(2)
		}
	}()
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	go func() { <-interrupts; mark(dir, role+".break", "received") }()
	mark(dir, role, fmt.Sprint(os.Getpid()))
	switch role {
	case "outer":
		launch(dir, "ownerA", mode, 0)
		launch(dir, "ownerB", mode, 0)
		if mode == "outer-break" {
			await(dir, "go")
			broadcast(dir, []string{"outer"})
			mark(dir, "sent", "")
		}
	case "ownerA", "ownerB":
		op := role[len(role)-1:]
		h := job()
		defer windows.CloseHandle(h)
		launch(dir, "tool"+op, mode, h)
		for _, name := range []string{"tool" + op, "child" + op} {
			must(windows.CloseHandle(member(dir, name, h)))
		}
		mark(dir, role+".ready", "")
		if op == "A" {
			await(dir, "go")
			time.Sleep(200 * time.Millisecond)
			switch mode {
			case "shared":
				broadcast(dir, all)
			case "private":
				broadcast(dir, a)
			case "outer-break":
				await(dir, "sent")
			}
			if mode != "force" {
				time.Sleep(500 * time.Millisecond)
			}
			force(h)
			mark(dir, "drained", "")
		}
	case "toolA", "toolB":
		launch(dir, "child"+role[len(role)-1:], mode, 0)
	}
	if slices.Contains(b, role) || role == "outer" {
		await(dir, "ping")
		mark(dir, role+".pong", "ok")
	}
	time.Sleep(time.Minute)
}

func wait(h windows.Handle, ms uint32, want uint32) {
	got, err := windows.WaitForSingleObject(h, ms)
	must(err)
	if got != want {
		panic(fmt.Sprintf("wait %d, want %d", got, want))
	}
}

// TestNestedTimeout separates signal delivery from survival and job drain.
func TestNestedTimeout(t *testing.T) {
	for _, mode := range []string{"shared", "private", "force", "outer-break"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			guard := job()
			defer windows.CloseHandle(guard)
			defer force(guard)
			launch(dir, "outer", mode, guard)
			await(dir, "ownerA.ready")
			await(dir, "ownerB.ready")
			handles := map[string]windows.Handle{}
			for _, role := range all {
				h := member(dir, role, guard)
				defer windows.CloseHandle(h)
				wait(h, 0, uint32(windows.WAIT_TIMEOUT))
				handles[role] = h
			}
			mark(dir, "go", "")
			await(dir, "drained")
			for _, role := range a[1:] {
				wait(handles[role], 5000, windows.WAIT_OBJECT_0)
			}
			time.Sleep(250 * time.Millisecond)
			mark(dir, "ping", "")
			for _, role := range append([]string{"outer"}, b...) {
				await(dir, role+".pong")
			}
			var got []string
			for _, role := range all {
				if _, err := os.Stat(filepath.Join(dir, role+".break")); err == nil {
					got = append(got, role)
				} else if !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			t.Logf("%s: observed break=%v; A drained, B and outer replied", mode, got)
			want := map[string][]string{"shared": all, "private": a, "force": nil, "outer-break": {"outer"}}[mode]
			if !slices.Equal(got, want) {
				t.Errorf("expected break=%v", want)
			}
			force(guard)
			for _, h := range handles {
				wait(h, 5000, windows.WAIT_OBJECT_0)
			}
		})
	}
}
