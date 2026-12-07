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
	job windows.Handle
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
//
// The job is not set to end its processes when its last handle is closed.
// The runner closes the handle when it exits, and processes that a request
// asks to keep must outlive that.
func newTree(cmd *exec.Cmd) (*tree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		abandon(cmd)
		return nil, fmt.Errorf("creating a job object: %w", err)
	}
	pid := uint32(cmd.Process.Pid)
	if err := assignToJob(job, pid); err != nil {
		abandon(cmd)
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("putting the command into its job object: %w", err)
	}
	if err := resume(pid); err != nil {
		abandon(cmd)
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("letting the command run: %w", err)
	}
	return &tree{job: job}, nil
}

// abandon ends a command that never got to run.
func abandon(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

func assignToJob(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	return windows.AssignProcessToJobObject(job, process)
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

// closing holds the processes whose windows closeWindowsOf is closing, and
// closed what it found. The callback that Windows calls for each window
// uses them; a callback cannot be handed a Go pointer. A runner has one tree
// and stops it from one goroutine, so there is never more than one user.
var (
	closing map[uint32]bool
	closed  struct {
		posted int
		// failure is the first refusal of a close message.
		failure error
	}
)

// closeCallback is made once: Windows callbacks made by Go are never
// released.
var closeCallback = sync.OnceValue(func() uintptr {
	return windows.NewCallback(func(window windows.HWND, _ uintptr) uintptr {
		var owner uint32
		if _, err := windows.GetWindowThreadProcessId(window, &owner); err == nil && closing[owner] {
			// The message is posted, not sent: a program that does not
			// answer must not hold the runner.
			if ok, _, err := postMessage.Call(uintptr(window), wmClose, 0, 0); ok != 0 {
				closed.posted++
			} else if closed.failure == nil {
				closed.failure = fmt.Errorf("posting a close message to a window of process %d: %w", owner, err)
			}
		}
		// A value other than zero goes on to the next window.
		return 1
	})
})

// closeWindows posts a close message to every top-level window that belongs
// to a process of the tree.
func (t *tree) closeWindows() error {
	members, err := t.processIDs()
	if err != nil {
		return fmt.Errorf("listing the processes of the job: %w", err)
	}
	_, err = closeWindowsOf(members)
	return err
}

// closeWindowsOf posts a close message to every top-level window that
// belongs to one of the processes, and returns the number of windows it
// posted to.
func closeWindowsOf(pids []uint32) (int, error) {
	closing = map[uint32]bool{}
	for _, pid := range pids {
		closing[pid] = true
	}
	closed.posted, closed.failure = 0, nil
	if err := windows.EnumWindows(closeCallback(), nil); err != nil {
		return closed.posted, fmt.Errorf("going through the windows: %w", err)
	}
	return closed.posted, closed.failure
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

// queryInformationJobObject is called through a lazy procedure and not
// through the function of the same name in golang.org/x/sys. That function
// takes the buffer as an integer. A buffer on a goroutine's stack moves when
// the stack grows, and an integer does not follow it: Windows then fills
// memory that is no longer the buffer, and the caller reads zeros. Call
// keeps what its arguments point to in one place.
var queryInformationJobObject = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryInformationJobObject")

// query asks the job for one class of information, into the buffer.
func (t *tree) query(class int32, buffer unsafe.Pointer, size uintptr) error {
	if ok, _, err := queryInformationJobObject.Call(uintptr(t.job), uintptr(class), uintptr(buffer), size, 0); ok == 0 {
		return err
	}
	return nil
}

// processIDs returns the process IDs of the members of the job.
func (t *tree) processIDs() ([]uint32, error) {
	var list jobProcessIDs
	err := t.query(windows.JobObjectBasicProcessIdList, unsafe.Pointer(&list), unsafe.Sizeof(list))
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return nil, err
	}
	ids := make([]uint32, 0, list.InList)
	for _, id := range list.IDs[:min(int(list.InList), len(list.IDs))] {
		ids = append(ids, uint32(id))
	}
	return ids, nil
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

// count returns the number of processes of the tree that are running. When
// the job cannot be asked, the tree counts as empty: there is then nothing
// the runner could do with it either.
func (t *tree) count() int {
	var accounting jobAccounting
	if err := t.query(windows.JobObjectBasicAccountingInformation, unsafe.Pointer(&accounting), unsafe.Sizeof(accounting)); err != nil {
		return 0
	}
	return int(accounting.ActiveProcesses)
}

// alive reports whether the tree still has a running process.
func (t *tree) alive() bool {
	return t.count() > 0
}

// close gives the job object back. Its processes are not affected.
func (t *tree) close() {
	_ = windows.CloseHandle(t.job)
}
