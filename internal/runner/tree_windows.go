package runner

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tree is a command and everything it started: the members of a job object
// that the command was put into before it ran a single instruction
// (ADR 0014). A process cannot leave the job, and the processes it starts
// are members too. Processes that are started for the command by something
// else, such as a service or the task scheduler, are not (ADR 0018).
type tree struct {
	job     windows.Handle
	command windows.Handle
}

// prepareTree makes the command start suspended, so that newTree can put it
// into the job before it starts anything itself.
func prepareTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
}

// newTree puts a command that was started after prepareTree into a job
// object of its own and lets it run. A command that cannot be put there is
// ended: it could not be stopped later.
func newTree(cmd *exec.Cmd, keep bool) (*tree, error) {
	job, err := createJob(keep)
	if err != nil {
		abandon(cmd)
		return nil, fmt.Errorf("creating a job object: %w", err)
	}
	pid := uint32(cmd.Process.Pid)
	command, err := assignToJob(job, pid)
	if err != nil {
		abandon(cmd)
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("putting the command into its job object: %w", err)
	}
	t := &tree{job: job, command: command}
	if err := resume(pid); err != nil {
		abandon(cmd)
		t.close()
		return nil, fmt.Errorf("letting the command run: %w", err)
	}
	return t, nil
}

// Keep the job handle private so runner loss closes the last handle and
// terminates assigned processes. Kept helpers must survive normal close.
func createJob(keep bool) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || keep {
		return job, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if ok, _, err := setInformationJobObject.Call(uintptr(job), windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("setting kill on job close: %w", err)
	}
	return job, nil
}

// abandon ends a command that never got to run.
func abandon(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

// Keep the original handle to observe exit even after Wait releases
// its own handle. Looking up the PID later could find a different process.
func assignToJob(job windows.Handle, pid uint32) (windows.Handle, error) {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return 0, err
	}
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		_ = windows.CloseHandle(process)
		return 0, err
	}
	return process, nil
}

func (t *tree) commandExited() bool {
	return processExited(t.command)
}

// resume lets a process run that was created suspended. Such a process has
// one thread. Go does not hand out the handle of that thread, so it is
// looked up among the threads of the system.
func resume(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	resumed := 0
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		if err := resumeThread(entry.ThreadID); err != nil {
			return err
		}
		resumed++
	}
	if resumed == 0 {
		return errors.New("the command has no thread to resume")
	}
	return nil
}

func resumeThread(id uint32) error {
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, id)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)
	_, err = windows.ResumeThread(thread)
	return err
}

// requestStop asks every process of the tree to end. Windows has no single
// way to ask, so two are used: console programs react to a break event, and
// programs with windows to a close message (ADR 0014).
func (t *tree) requestStop() error {
	return errors.Join(breakConsole(), t.closeWindows())
}

// breakConsole sends a break event to every process on the runner's
// console, which is what Ctrl+Break in a console window does.
//
// The runner has a console of its own, without a window (ADR 0025), and the
// command and what it started inherited it. Nothing else is attached to it,
// so the event reaches the tree and the runner, which ignores it
// (prepareConsole). A process that was given a console of its own is not
// reached.
func breakConsole() error {
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0); err != nil {
		return fmt.Errorf("sending a break event to the console: %w", err)
	}
	return nil
}

// wmClose is the message a window receives when the user closes it.
const wmClose = 0x0010

// postMessage is not among the functions that golang.org/x/sys wraps.
var postMessage = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")

// closing holds the processes whose windows closeWindows is closing, and
// closeFailure the first refusal of a close message. The callback that
// Windows calls for each window uses them; a callback cannot be handed a Go
// pointer. A runner has one tree and stops it from one goroutine, so there
// is never more than one user.
var (
	closing      map[uint32]bool
	closeFailure error
)

// closeCallback is made once: Windows callbacks made by Go are never
// released.
var closeCallback = sync.OnceValue(func() uintptr {
	return windows.NewCallback(func(window windows.HWND, _ uintptr) uintptr {
		var owner uint32
		if _, err := windows.GetWindowThreadProcessId(window, &owner); err == nil && closing[owner] {
			// The message is posted, not sent: a program that does not
			// answer must not hold the runner.
			if ok, _, err := postMessage.Call(uintptr(window), wmClose, 0, 0); ok == 0 && closeFailure == nil {
				closeFailure = fmt.Errorf("posting a close message to a window of process %d: %w", owner, err)
			}
		}
		// A value other than zero goes on to the next window.
		return 1
	})
})

// closeWindows posts a close message to every top-level window that belongs
// to a process of the tree.
func (t *tree) closeWindows() error {
	members, _, err := t.processIDs()
	if err != nil {
		return fmt.Errorf("listing the processes of the job: %w", err)
	}
	closing = map[uint32]bool{}
	for _, pid := range members {
		closing[pid] = true
	}
	closeFailure = nil
	if err := windows.EnumWindows(closeCallback(), nil); err != nil {
		return fmt.Errorf("going through the windows: %w", err)
	}
	return closeFailure
}

// jobProcessIDs is JOBOBJECT_BASIC_PROCESS_ID_LIST with room for as many
// processes as one command can be expected to have started. With more, the
// first ones are returned, which is enough to ask them to stop; the forced
// end does not depend on this list.
type jobProcessIDs struct {
	Assigned uint32
	InList   uint32
	IDs      [1024]uintptr
}

// The x/sys wrappers take the buffers as integers, which do not follow
// stack growth. Call keeps each buffer in place while Windows uses it.
var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	setInformationJobObject   = kernel32.NewProc("SetInformationJobObject")
	queryInformationJobObject = kernel32.NewProc("QueryInformationJobObject")
)

// query asks the job for one class of information, into the buffer.
func (t *tree) query(class int32, buffer unsafe.Pointer, size uintptr) error {
	if ok, _, err := queryInformationJobObject.Call(uintptr(t.job), uintptr(class), uintptr(buffer), size, 0); ok == 0 {
		return err
	}
	return nil
}

// processIDs returns the process IDs of the members of the job, and how
// many more members there are than the list has room for.
//
// A process that has exited can still be in the list for a moment: see
// count.
func (t *tree) processIDs() (ids []uint32, unlisted int, err error) {
	var list jobProcessIDs
	err = t.query(windows.JobObjectBasicProcessIdList, unsafe.Pointer(&list), unsafe.Sizeof(list))
	full := errors.Is(err, windows.ERROR_MORE_DATA)
	if err != nil && !full {
		return nil, 0, err
	}
	listed := min(int(list.InList), len(list.IDs))
	ids = make([]uint32, 0, listed)
	for _, id := range list.IDs[:listed] {
		ids = append(ids, uint32(id))
	}
	// The number of assigned processes says how many were left out only
	// when Windows reports that the list is full. Otherwise it can be
	// larger than the list by a process that has just exited, which the
	// list no longer holds and the number still includes.
	if full {
		unlisted = max(int(list.Assigned)-listed, 0)
	}
	return ids, unlisted, nil
}

// kill ends every process of the tree at once.
func (t *tree) kill() error {
	return windows.TerminateJobObject(t.job, killExitCode)
}

// killExitCode is the exit code that a process ended by the runner has.
const killExitCode = 1

// jobAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION, which
// golang.org/x/sys does not define.
type jobAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// count returns the number of processes of the tree that are running: the
// members of the job that have not exited. When the job cannot be asked,
// the tree counts as empty: there is then nothing the runner could do with
// it either.
//
// The job's own numbers must not be used for this: neither ActiveProcesses
// in its accounting nor the number of assigned processes that comes with
// the list. Windows tells whoever waits for a process that it has exited
// before it takes the process out of those numbers, and at times before it
// takes it out of the list. The runner counts what a command left behind
// right after it has waited for the command, and on a busy machine it found
// the command itself still counted about once in a hundred times, for up to
// several milliseconds. It then reported one leftover process too many. So
// the members are taken from the list, and each is asked whether it has
// exited, which is the same question the wait for the command answered.
func (t *tree) count() int {
	ids, unlisted, err := t.processIDs()
	if err != nil {
		return 0
	}
	// Members that the list has no room for cannot be asked, and count.
	running := unlisted
	for _, id := range ids {
		if hasNotExited(id) {
			running++
		}
	}
	return running
}

// hasNotExited reports whether the process with the given ID, taken from
// the list of a job, is still running.
func hasNotExited(pid uint32) bool {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		// Windows answers "invalid parameter" for an ID that no process
		// has: the process ended, and was cleared away, since the list was
		// read. Any other refusal is about a process that is there and may
		// not be looked at, such as one of another account. It counts, as
		// it does for the job.
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(process)
	return !processExited(process)
}

func processExited(process windows.Handle) bool {
	// A process handle is signalled from the moment the process has exited,
	// so a wait of no time at all tells whether it has.
	event, err := windows.WaitForSingleObject(process, 0)
	return err == nil && event == windows.WAIT_OBJECT_0
}

// alive reports whether the tree still has a process, by the job's own
// count. A process that has just exited is in that count for a moment
// longer (see count). Here that only makes the runner wait that moment
// longer for a tree to be gone, and one call answers for a job of any size.
func (t *tree) alive() bool {
	var accounting jobAccounting
	if err := t.query(windows.JobObjectBasicAccountingInformation, unsafe.Pointer(&accounting), unsafe.Sizeof(accounting)); err != nil {
		// A query can fail even when termination is allowed. Treating
		// that as drain skips force and can strand children with keep.
		return true
	}
	return accounting.ActiveProcesses > 0
}

// close releases both handles, triggering termination of any remaining
// job members unless the request asked to keep them.
func (t *tree) close() {
	_ = windows.CloseHandle(t.command)
	_ = windows.CloseHandle(t.job)
}
