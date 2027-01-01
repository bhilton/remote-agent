package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func launchDefault(cmd *exec.Cmd, r *run) (*started, error) {
	return startTree(cmd, r.request.KeepsLeftovers())
}

func startTree(cmd *exec.Cmd, keep bool) (*started, error) {
	job, err := createJob(keep)
	if err != nil {
		return nil, fmt.Errorf("creating a job object: %w", err)
	}
	proc, err := createSuspended(cmd, job)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	return resumeCommand(proc, job)
}

// resumeCommand takes ownership of all three handles. The waiter may
// outlive tree.close after a collection timeout, so the check before
// force needs its own handle to the same process (ADR 0014).
func resumeCommand(proc *windows.ProcessInformation, job windows.Handle) (*started, error) {
	defer windows.CloseHandle(proc.Thread)
	self := windows.CurrentProcess()
	var command windows.Handle
	if err := windows.DuplicateHandle(self, proc.Process, self, &command, windows.SYNCHRONIZE, false, 0); err != nil {
		defer windows.CloseHandle(job)
		return nil, errors.Join(fmt.Errorf("duplicating command handle: %w", err), abortSuspended(proc.Process))
	}
	t := &tree{job: job, command: command}
	if _, err := windows.ResumeThread(proc.Thread); err != nil {
		defer t.close()
		return nil, errors.Join(fmt.Errorf("resuming primary thread: %w", err), abortSuspended(proc.Process))
	}
	return &started{pid: int(proc.ProcessId), tree: t, wait: func() exit { return waitCommand(proc.Process) }}, nil
}

// A keep job does not terminate its members on close. Even a failed
// termination must not leave the runner waiting forever.
func abortSuspended(process windows.Handle) error {
	defer windows.CloseHandle(process)
	err := windows.TerminateProcess(process, killExitCode)
	return errors.Join(err, waitProcess(process, uint32(killWait.Milliseconds())))
}

func waitProcess(process windows.Handle, limit uint32) error {
	event, err := windows.WaitForSingleObject(process, limit)
	if err != nil {
		return err
	}
	if event != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("waiting for command exit returned event %d", event)
	}
	return nil
}

func waitCommand(process windows.Handle) exit {
	defer windows.CloseHandle(process)
	if err := waitProcess(process, windows.INFINITE); err != nil {
		return exit{err: err}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		return exit{err: err}
	}
	return exit{code: int64(code), matchesForce: code == killExitCode}
}

// Assign during creation so that even runner loss before resume cannot
// strand a suspended command under the default policy.
func createSuspended(cmd *exec.Cmd, job windows.Handle) (*windows.ProcessInformation, error) {
	path, err := windowsApplication(cmd)
	if err != nil {
		return nil, err
	}
	app, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windowsCommandLine(cmd))
	if err != nil {
		return nil, err
	}
	var dir *uint16
	if cmd.Dir != "" {
		dir, err = windows.UTF16PtrFromString(cmd.Dir)
		if err != nil {
			return nil, err
		}
	}
	env := windowsEnvironment(cmd)
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	const jobList = 0x2000d // PROC_THREAD_ATTRIBUTE_JOB_LIST
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return nil, fmt.Errorf("setting command job: %w", err)
	}

	// Only duplicate the streams for inheritance. Inheriting the job
	// itself would defeat kill-on-close when the runner dies.
	var handles [3]windows.Handle
	for i, stream := range []any{cmd.Stdin, cmd.Stdout, cmd.Stderr} {
		handles[i], err = childStream(stream, i == 0)
		if err != nil {
			return nil, fmt.Errorf("preparing command stream %d: %w", i, err)
		}
		defer windows.CloseHandle(handles[i])
	}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return nil, fmt.Errorf("setting command handles: %w", err)
	}
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.ProcThreadAttributeList = attrs.List()
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = handles[0], handles[1], handles[2]
	var proc windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED
	if err := windows.CreateProcess(app, line, nil, nil, true, flags, &env[0], dir, &startup.StartupInfo, &proc); err != nil {
		return nil, &os.PathError{Op: "CreateProcess", Path: path, Err: err}
	}
	return &proc, nil
}

func childStream(stream any, input bool) (windows.Handle, error) {
	file, ok := stream.(*os.File)
	if stream == nil {
		mode := os.O_WRONLY
		if input {
			mode = os.O_RDONLY
		}
		null, err := os.OpenFile(os.DevNull, mode, 0)
		if err != nil {
			return 0, err
		}
		defer null.Close()
		file = null
	} else if !ok || file == nil {
		return 0, errors.New("expected a file")
	}
	var handle windows.Handle
	self := windows.CurrentProcess()
	err := windows.DuplicateHandle(self, windows.Handle(file.Fd()), self, &handle, 0, true, windows.DUPLICATE_SAME_ACCESS)
	runtime.KeepAlive(file)
	return handle, err
}

func windowsCommandLine(cmd *exec.Cmd) string {
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.CmdLine != "" {
		return cmd.SysProcAttr.CmdLine
	}
	args := make([]string, len(cmd.Args))
	for i, arg := range cmd.Args {
		args[i] = syscall.EscapeArg(arg)
	}
	return strings.Join(args, " ")
}

// Environ applies overrides case-insensitively. Match syscall's ASCII
// sort by name only, since '=' can sort after a longer name's next byte.
func windowsEnvironment(cmd *exec.Cmd) []uint16 {
	env := cmd.Environ()
	key := func(entry string) string {
		name, _, _ := strings.Cut(entry, "=")
		return strings.Map(func(r rune) rune {
			if 'a' <= r && r <= 'z' {
				return r - ('a' - 'A')
			}
			return r
		}, name)
	}
	slices.SortFunc(env, func(a, b string) int { return strings.Compare(key(a), key(b)) })
	return utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
}
