package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var isProcessInJob = kernel32.NewProc("IsProcessInJob")

// Scratch launch probe. No user code can run before the membership check.
func launchDefault(cmd *exec.Cmd, r *run) (processTree, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	job, err := createJob(r.request.KeepsLeftovers())
	if err != nil {
		return nil, err
	}
	target := job
	if probeFile(cmd.Dir, "atomic-invalid-235") {
		target = 0
	}
	proc, err := createSuspended(cmd, target)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	defer windows.CloseHandle(proc.Thread)
	t := &tree{job: job, command: proc.Process}
	if err := resumeProbe(cmd, proc, target); err != nil {
		// Closing a keep job cannot terminate a suspended process.
		killErr := windows.TerminateProcess(proc.Process, killExitCode)
		_, waitErr := windows.WaitForSingleObject(proc.Process, windows.INFINITE)
		t.close()
		return nil, errors.Join(err, killErr, waitErr)
	}
	return t, nil
}

func resumeProbe(cmd *exec.Cmd, proc *windows.ProcessInformation, target windows.Handle) error {
	if target == 0 {
		return errors.New("unexpected creation with invalid job")
	}
	var member int32
	if ok, _, err := isProcessInJob.Call(uintptr(proc.Process), uintptr(target), uintptr(unsafe.Pointer(&member))); ok == 0 {
		return fmt.Errorf("checking job membership: %w", err)
	}
	if member == 0 {
		return errors.New("command outside requested job")
	}
	// Bridge cmd.Wait while the original handle pins the suspended process.
	process, err := os.FindProcess(int(proc.ProcessId))
	if err != nil {
		return err
	}
	if probeFile(cmd.Dir, "atomic-hold-235") {
		if err := holdSuspended(cmd.Dir, proc.ProcessId); err != nil {
			process.Release()
			return err
		}
	}
	if _, err := windows.ResumeThread(proc.Thread); err != nil {
		process.Release()
		return fmt.Errorf("resuming primary thread: %w", err)
	}
	cmd.Process = process
	return nil
}

func probeFile(dir, name string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.Mode().IsRegular()
}

func holdSuspended(dir string, pid uint32) error {
	tmp := filepath.Join(dir, "suspended.tmp")
	if err := os.WriteFile(tmp, fmt.Appendf(nil, "%d %d", os.Getpid(), pid), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "suspended")); err != nil {
		return err
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		if probeFile(dir, "release") {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("timed out waiting for release")
}

func createSuspended(cmd *exec.Cmd, job windows.Handle) (*windows.ProcessInformation, error) {
	path := cmd.Path
	// Probe ordinary relative paths only. A missing explicit .exe must
	// not resolve to .exe.exe, even when that second file exists.
	if filepath.IsAbs(cmd.Dir) && filepath.VolumeName(path) == "" && len(path) > 0 && !os.IsPathSeparator(path[0]) && strings.ContainsAny(path, "\\/") {
		path = filepath.Join(cmd.Dir, path)
		if filepath.Ext(path) == "" {
			resolved, err := exec.LookPath(path)
			if err != nil {
				return nil, err
			}
			path = resolved
		}
	}
	app, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	commandLine := windows.ComposeCommandLine(cmd.Args)
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.CmdLine != "" {
		commandLine = cmd.SysProcAttr.CmdLine
	}
	line, err := windows.UTF16PtrFromString(commandLine)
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
	vars := cmd.Environ()
	slices.SortFunc(vars, func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) })
	env := utf16.Encode([]rune(strings.Join(vars, "\x00") + "\x00\x00"))

	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	const jobList = 0x2000d // PROC_THREAD_ATTRIBUTE_JOB_LIST
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return nil, fmt.Errorf("attribute rejected: %w", err)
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
			return nil, fmt.Errorf("child stream %d must be a file", i)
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
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcess(app, line, nil, nil, true, flags, &env[0], dir, &startup.StartupInfo, &proc); err != nil {
		return nil, fmt.Errorf("creation rejected: %w", err)
	}
	return &proc, nil
}
