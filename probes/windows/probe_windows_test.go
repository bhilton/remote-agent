// Package probe measures Windows job lifetime under abrupt owner loss.
package probe

import (
	"fmt"
	"os"
	"path/filepath"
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

func newJob(kill bool) windows.Handle {
	h, err := windows.CreateJobObject(nil, nil)
	must(err)
	if kill {
		var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if ok, _, err := kernel.NewProc("SetInformationJobObject").Call(uintptr(h), windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
			panic(err)
		}
	}
	return h
}

func membership(process, job windows.Handle, want bool) {
	var member uint32
	if ok, _, err := kernel.NewProc("IsProcessInJob").Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member))); ok == 0 {
		panic(err)
	}
	if (member != 0) != want {
		panic(fmt.Sprintf("job membership %d, want %t", member, want))
	}
}

// Start suspended even with atomic placement so the barrier can distinguish
// death before assignment from death before the target executes.
func create(dir, role, mode string, atomicJob windows.Handle) windows.ProcessInformation {
	exe, err := os.Executable()
	must(err)
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "probe", dir, role, mode}))
	must(err)
	var info windows.ProcessInformation
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup.StartupInfo))
	flags := uint32(windows.CREATE_SUSPENDED)
	if atomicJob != 0 {
		attrs, err := windows.NewProcThreadAttributeList(1)
		must(err)
		defer attrs.Delete()
		const jobList = 0x2000d // PROC_THREAD_ATTRIBUTE_JOB_LIST
		must(attrs.Update(jobList, unsafe.Pointer(&atomicJob), unsafe.Sizeof(atomicJob)))
		startup.ProcThreadAttributeList = attrs.List()
		startup.Cb = uint32(unsafe.Sizeof(startup))
		flags |= windows.EXTENDED_STARTUPINFO_PRESENT
	}
	must(windows.CreateProcess(nil, cmd, nil, nil, false, flags, nil, nil, &startup.StartupInfo, &info))
	return info
}

func resume(p windows.ProcessInformation) {
	n, err := windows.ResumeThread(p.Thread)
	must(err)
	if n != 1 {
		panic(fmt.Sprintf("unexpected suspend count %d", n))
	}
	must(windows.CloseHandle(p.Thread))
}

func mark(dir, name, content string) {
	tmp := filepath.Join(dir, name+".tmp")
	must(os.WriteFile(tmp, []byte(content), 0600))
	must(os.Rename(tmp, filepath.Join(dir, name)))
}

func await(dir, name string) string {
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			return string(b)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "failure")); err == nil {
			panic(string(b))
		}
		time.Sleep(10 * time.Millisecond)
	}
	panic("timeout waiting for " + name)
}

func suspended(mode string) bool { return mode == "unassigned" || mode == "atomic" }

// TestMain lets the test executable play the job owner and both generations
// of members without a shell or inherited coordination handles.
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
	switch role {
	case "owner":
		job := newJob(mode != "plain")
		var atCreation windows.Handle
		if mode == "atomic" || mode == "atomic-running" {
			atCreation = job
		}
		p := create(dir, "tool", mode, atCreation)
		if atCreation == 0 && mode != "unassigned" {
			must(windows.AssignProcessToJobObject(job, p.Process))
		}
		membership(p.Process, job, mode != "unassigned")
		var child uint32
		if !suspended(mode) {
			resume(p)
			_, err := fmt.Sscan(await(dir, "child"), &child)
			must(err)
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, child)
			must(err)
			membership(h, job, true)
			must(windows.CloseHandle(h))
		}
		mark(dir, "ready", fmt.Sprint(p.ProcessId, " ", child, " ", job))
	case "tool":
		child := create(dir, "child", mode, 0)
		resume(child)
	case "child":
		mark(dir, "child", fmt.Sprint(os.Getpid()))
	default:
		panic("unknown role")
	}
	for until := time.Now().Add(time.Minute); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "ping")); err == nil {
			mark(dir, role+"-pong", "ok")
			break
		}
	}
	time.Sleep(time.Minute)
}

func wait(h windows.Handle, ms uint32, want uint32) {
	event, err := windows.WaitForSingleObject(h, ms)
	must(err)
	if event != want {
		panic(fmt.Sprintf("handle %d wait(%d) = %d, want %d", h, ms, event, want))
	}
}

func cleanGuard(job windows.Handle) {
	defer windows.CloseHandle(job)
	must(windows.TerminateJobObject(job, 77))
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION has four times and four counters.
		var info struct {
			Times                             [4]int64
			Faults, Total, Active, Terminated uint32
		}
		if ok, _, err := kernel.NewProc("QueryInformationJobObject").Call(uintptr(job), windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0); ok == 0 {
			panic(err)
		}
		if info.Active == 0 {
			return
		}
	}
	panic("guard did not drain")
}

type operation struct {
	dir     string
	owner   windows.Handle
	members []windows.Handle
	extra   windows.Handle
}

func start(t *testing.T, guard windows.Handle, mode string) operation {
	dir := t.TempDir()
	p := create(dir, "owner", mode, 0)
	t.Cleanup(func() { windows.CloseHandle(p.Process) })
	if err := windows.AssignProcessToJobObject(guard, p.Process); err != nil {
		must(windows.TerminateProcess(p.Process, 1))
		panic(err)
	}
	resume(p)
	var tool, child uint32
	var remoteJob windows.Handle
	_, err := fmt.Sscan(await(dir, "ready"), &tool, &child, &remoteJob)
	must(err)
	op := operation{dir: dir, owner: p.Process}
	for _, pid := range []uint32{tool, child} {
		if pid == 0 && suspended(mode) {
			continue
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_INFORMATION, false, pid)
		must(err)
		t.Cleanup(func() { windows.CloseHandle(h) })
		membership(h, guard, true)
		wait(h, 0, uint32(windows.WAIT_TIMEOUT))
		op.members = append(op.members, h)
	}
	if mode == "duplicate" {
		must(windows.DuplicateHandle(p.Process, remoteJob, windows.CurrentProcess(), &op.extra, 0, false, windows.DUPLICATE_SAME_ACCESS))
	}
	return op
}

func (op operation) challenge() {
	mark(op.dir, "ping", "")
	await(op.dir, "tool-pong")
	await(op.dir, "child-pong")
}

func (op operation) crash() {
	must(windows.TerminateProcess(op.owner, 88))
	wait(op.owner, 5000, windows.WAIT_OBJECT_0)
}

func (op operation) drained() {
	for _, h := range op.members {
		wait(h, 5000, windows.WAIT_OBJECT_0)
	}
}

// TestOwnerLoss compares launch and handle lifetime independently of the
// runner's journal. A separate guard owns every process, even the controls.
func TestOwnerLoss(t *testing.T) {
	for _, mode := range []string{"unassigned", "atomic", "plain", "close", "atomic-running", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			guard := newJob(true)
			defer cleanGuard(guard)
			a := start(t, guard, mode)
			b := start(t, guard, "close")
			a.crash()
			switch mode {
			case "unassigned":
				wait(a.members[0], 300, uint32(windows.WAIT_TIMEOUT))
				if _, err := os.Stat(filepath.Join(a.dir, "child")); !os.IsNotExist(err) {
					t.Fatal("suspended tool executed or cannot be inspected")
				}
			case "plain":
				a.challenge()
			case "duplicate":
				a.challenge()
				must(windows.CloseHandle(a.extra))
				a.drained()
			default:
				a.drained()
			}
			b.challenge()
			b.crash()
			b.drained()
			t.Logf("%s: owner lost, checked %d members, sibling responded and drained", mode, len(a.members))
		})
	}
}
