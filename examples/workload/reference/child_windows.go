package main

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	setJob   = kernel32.NewProc("SetInformationJobObject")
	queryJob = kernel32.NewProc("QueryInformationJobObject")
)

type childTree struct{ job windows.Handle }

func newChildTree() (childTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return childTree{}, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if ok, _, err := setJob.Call(uintptr(job), windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		windows.CloseHandle(job)
		return childTree{}, err
	}
	return childTree{job}, nil
}

// exec.Cmd.Start cannot set PROC_THREAD_ATTRIBUTE_JOB_LIST. Assigning
// afterwards would let an installer launch an uncontained child.
func (tree childTree) start(cmd *exec.Cmd) (func() error, error) {
	app, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil {
		return nil, err
	}
	dir, err := windows.UTF16PtrFromString(cmd.Dir)
	if err != nil {
		return nil, err
	}
	vars := cmd.Environ()
	slices.SortFunc(vars, func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) })
	env := utf16.Encode([]rune(strings.Join(vars, "\x00") + "\x00\x00"))

	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	const jobList = 0x2000d
	if err := attrs.Update(jobList, unsafe.Pointer(&tree.job), unsafe.Sizeof(tree.job)); err != nil {
		return nil, err
	}

	// As with os/exec, duplicate just the standard streams for inheritance.
	// The job handle must stay private so owner loss terminates the tree.
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	var handles [3]windows.Handle
	for i, stream := range []any{cmd.Stdin, cmd.Stdout, cmd.Stderr} {
		f, ok := stream.(*os.File)
		if stream == nil {
			f = null
		} else if !ok {
			return nil, fmt.Errorf("installer stream %d must be a file", i)
		}
		self := windows.CurrentProcess()
		if err := windows.DuplicateHandle(self, windows.Handle(f.Fd()), self, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return nil, err
		}
		defer windows.CloseHandle(handles[i])
	}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return nil, err
	}
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.ProcThreadAttributeList = attrs.List()
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = handles[0], handles[1], handles[2]
	var proc windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(app, line, nil, nil, true, flags, &env[0], dir, &startup.StartupInfo, &proc); err != nil {
		return nil, err
	}
	windows.CloseHandle(proc.Thread)
	return func() error {
		defer windows.CloseHandle(proc.Process)
		if _, err := windows.WaitForSingleObject(proc.Process, windows.INFINITE); err != nil {
			return err
		}
		var code uint32
		if err := windows.GetExitCodeProcess(proc.Process, &code); err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("installer exited with code %d", code)
		}
		return nil
	}, nil
}

func (tree childTree) active() (bool, error) {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION, absent from x/sys.
	var info struct {
		Times                             [4]int64
		Faults, Total, Active, Terminated uint32
	}
	if ok, _, err := queryJob.Call(uintptr(tree.job), windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0); ok == 0 {
		return true, err
	}
	return info.Active != 0, nil
}

func (tree childTree) kill() error  { return windows.TerminateJobObject(tree.job, 1) }
func (tree childTree) close() error { return windows.CloseHandle(tree.job) }
