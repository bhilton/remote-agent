//go:build windows

package runner

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bhilton/remote-agent/internal/detach"
	"github.com/bhilton/remote-agent/internal/process"
)

// crashCode is an exit code as a crash reports it: an access violation.
const crashCode = 0xC0000005

// dieAbnormally ends the process with the exit code of a crash.
func dieAbnormally() {
	_ = windows.TerminateProcess(windows.CurrentProcess(), crashCode)
	select {}
}

// Windows exit codes are unsigned. One above the signed range, which every
// crash has, must not come out negative.
func TestRunReportsALargeExitCodeUnsigned(t *testing.T) {
	p, _ := ran(t, standIn("out:before;die"))
	requireExited(t, p, crashCode)
}

// closedExit is the exit code of a stand-in whose window was closed.
const closedExit = 22

// platformStep carries out the steps that only Windows has:
//
//	window:PATH        open a window that is not shown, create PATH, and end
//	                   with closedExit once the window is closed
//	spawn-group:STEPS  as spawn, with the new process in a process group of
//	                   its own
//	close-windows:PID,WINDOW,PATH
//	                   post a close message to the windows of the process
//	                   PID, as the runner does, and write to PATH what
//	                   happened and what is seen of the window with the
//	                   handle WINDOW
func platformStep(name, value string) (code int, handled bool) {
	switch name {
	case "window":
		return windowUntilClosed(value), true
	case "spawn-group":
		err := spawn(value, func(cmd *exec.Cmd) {
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "spawn-group:", err)
			return 98, true
		}
		return 0, true
	case "close-windows":
		parts := strings.SplitN(value, ",", 3)
		id, _ := strconv.ParseUint(parts[0], 10, 32)
		writeFile(parts[2], closeReport(uint32(id), parts[1]))
		return 0, true
	}
	return 0, false
}

// closeReport posts a close message to the windows of a process and
// describes what this process saw of the window with the given handle and
// what the posting did.
func closeReport(pid uint32, window string) string {
	seen, found := topLevelWindows(window)
	handle, _ := strconv.ParseUint(window, 10, 64)
	var owner uint32
	_, ownerErr := windows.GetWindowThreadProcessId(windows.HWND(handle), &owner)
	posted, err := closeWindowsOf([]uint32{pid})
	return fmt.Sprintf("top-level windows seen: %d, the program's among them: %v, a window: %v, its process: %d (%v); posted to %d windows, error: %v",
		seen, found, windows.IsWindow(windows.HWND(handle)), owner, ownerErr, posted, err)
}

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	createWindowEx  = user32.NewProc("CreateWindowExW")
	getMessage      = user32.NewProc("GetMessageW")
	dispatchMessage = user32.NewProc("DispatchMessageW")
)

// windowMessage is the MSG structure of the Windows message loop.
type windowMessage struct {
	Window  uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	X, Y    int32
	Private uint32
}

// windowFailed is what the stand-in writes into its "ready" file when it
// could not open a window, which a machine without a desktop may refuse.
const windowFailed = "no window: "

// windowUntilClosed opens a top-level window that is not shown and handles
// its messages until the window is gone. The window is of a class that
// Windows provides, and reacts to a close message as every ordinary window
// does: it is destroyed.
func windowUntilClosed(ready string) int {
	// A window belongs to the thread that made it, and its messages are
	// read by that thread.
	runtime.LockOSThread()
	class, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("runner test")
	window, _, err := createWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0, 0, 0, 0, 0)
	if window == 0 {
		writeFile(ready, windowFailed+err.Error())
		return 96
	}
	// The numbers of the messages that arrive, for a test that has to show
	// what did not work.
	received := ""
	writeFile(ready+".messages", received)
	writeFile(ready, strconv.FormatUint(uint64(window), 10))
	var message windowMessage
	for windows.IsWindow(windows.HWND(window)) {
		if got, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0); int32(got) <= 0 {
			break
		}
		received += strconv.FormatUint(uint64(message.Message), 10) + " "
		writeFile(ready+".messages", received)
		_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
	return closedExit
}

// A program with a window is asked to stop by a close message to that
// window (ADR 0014). The stand-in ignores the break event, so that its end
// shows what the close message alone does.
func TestStopClosesTheWindowsOfTheTree(t *testing.T) {
	scratch := t.TempDir()
	request := standIn("ignore:" + scratch + "/asked;pid:" + scratch + "/pid;window:" + scratch + "/ready")
	request.GraceSeconds = seconds(20)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/pid")
	r.await(scratch + "/ready")
	window := content(t, scratch+"/ready")
	if strings.HasPrefix(window, windowFailed) {
		t.Skipf("this machine does not let a test open a window: %s", window)
	}
	asked := time.Now()
	r.stopNow()
	if !r.finishesWithin(5 * time.Second) {
		// Tells a runner that did not post the message from a program that
		// did not react to it: the test posts it too.
		t.Logf("not closed by the runner; messages the program received: %q; closing from the test: %s",
			content(t, scratch+"/ready.messages"), closeReport(uint32(r.pidIn(scratch+"/pid")), window))
	}
	p := r.finish()
	t.Logf("the program with a window ended %s after the stop was asked for: outcome %q, exit code %s, forced: %v, break event received: %v, messages: %q",
		time.Since(asked).Round(time.Millisecond), p.Outcome, describe(p.ExitCode), p.Stop != nil && p.Stop.Forced, r.exists(scratch+"/asked"),
		content(t, scratch+"/ready.messages"))

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, false)
	if p.ExitCode == nil || *p.ExitCode != closedExit {
		t.Errorf("exit code %s, want %d, with which the stand-in ends when its window is closed", describe(p.ExitCode), closedExit)
	}
}

// finishesWithin reports whether the process got its outcome within the
// limit.
func (r *runnerUnderTest) finishesWithin(limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if finished, err := r.dir.Finished(); err == nil && finished {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// The close message is posted by the runner, a process with a console that
// has no window (ADR 0025), to the windows of a program in a job object.
// This shows which of these conditions the message gets through: from the
// test itself and from a process started like a runner, to a program inside
// and outside a job.
func TestCloseMessageReachesAWindow(t *testing.T) {
	closers := map[string]func(t *testing.T, pid uint32, window string) string{
		"from the test": func(_ *testing.T, pid uint32, window string) string {
			return closeReport(pid, window)
		},
		"from a detached process": closeFromDetached,
	}
	targets := map[string]struct {
		steps string
		inJob bool
	}{
		"to a plain program":                    {steps: "window:"},
		"to a program in a job":                 {steps: "window:", inJob: true},
		"to a program in a job that handles it": {steps: "ignore:%s/asked;window:", inJob: true},
	}
	for closerName, closeWindowsOfProcess := range closers {
		for targetName, target := range targets {
			t.Run(closerName+" "+targetName, func(t *testing.T) {
				scratch := t.TempDir()
				steps := target.steps + scratch + "/ready"
				if strings.Contains(steps, "%s") {
					steps = fmt.Sprintf(target.steps, scratch) + scratch + "/ready"
				}
				cmd := exec.Command(os.Args[0])
				cmd.Env = append(os.Environ(), commandVar+"="+steps, "GORACE=atexit_sleep_ms=0")
				if target.inJob {
					prepareTree(cmd)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				ended := make(chan error, 1)
				go func() { ended <- cmd.Wait() }()
				t.Cleanup(func() { _ = cmd.Process.Kill(); <-ended; ended <- nil })
				if target.inJob {
					tree, err := newTree(cmd)
					if err != nil {
						t.Fatal(err)
					}
					defer tree.close()
					members, err := tree.processIDs()
					t.Logf("the program is process %d; the job lists %v, error: %v", cmd.Process.Pid, members, err)
				}
				if !awaitFile(scratch+"/ready", testTimeout) {
					t.Fatal("the program did not open its window")
				}
				window := content(t, scratch+"/ready")
				if strings.HasPrefix(window, windowFailed) {
					t.Skipf("this machine does not let a test open a window: %s", window)
				}
				t.Logf("closing: %s", closeWindowsOfProcess(t, uint32(cmd.Process.Pid), window))

				select {
				case <-ended:
					ended <- nil
					if code := cmd.ProcessState.ExitCode(); code != closedExit {
						t.Errorf("the program ended with exit code %d, want %d for a closed window", code, closedExit)
					}
				case <-time.After(10 * time.Second):
					t.Error("the program's window was not closed")
				}
			})
		}
	}
}

// closeFromDetached closes the windows of a process from a stand-in that is
// started the way a runner is.
func closeFromDetached(t *testing.T, pid uint32, window string) string {
	report := t.TempDir() + "/report"
	cmd, _, err := detach.Start(func() *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=close-windows:%d,%s,%s", commandVar, pid, window, report), "GORACE=atexit_sleep_ms=0")
		return cmd
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the detached process: %v", err)
	}
	return content(t, report)
}

// sought is the window that topLevelWindows looks for, and counted what it
// found; a Windows callback cannot be handed a Go pointer.
var (
	sought  uintptr
	counted struct {
		windows int
		found   bool
	}
)

// topLevelWindows counts the top-level windows that this process can see,
// and reports whether the window with the given handle is among them.
func topLevelWindows(handle string) (int, bool) {
	value, _ := strconv.ParseUint(handle, 10, 64)
	sought = uintptr(value)
	counted.windows, counted.found = 0, false
	_ = windows.EnumWindows(windows.NewCallback(func(window windows.HWND, _ uintptr) uintptr {
		counted.windows++
		counted.found = counted.found || uintptr(window) == sought
		return 1
	}), nil)
	return counted.windows, counted.found
}

// The break event goes to the whole console, not to one process group, so
// it also reaches a process that the command put into a group of its own.
// The command itself ignores the request here and is killed.
func TestStopReachesAProcessGroupOfItsOwn(t *testing.T) {
	scratch := t.TempDir()
	child := "handle:" + scratch + "/child-asked|pid:" + scratch + "/child-pid|touch:" + scratch + "/child-ready|await:" + scratch + "/never"
	request := standIn("ignore:" + scratch + "/asked;spawn-group:" + child + ";await:" + scratch + "/never")
	request.GraceSeconds = seconds(2)
	r := startRunner(t, recorded(t, request))
	r.pidFiles = append(r.pidFiles, scratch+"/child-pid")
	r.await(scratch + "/child-ready")
	r.stopNow()
	p := r.finish()

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, true)
	if !r.exists(scratch+"/asked") || !r.exists(scratch+"/child-asked") {
		t.Errorf("the request reached the command: %v, and the process in a group of its own: %v; want both",
			r.exists(scratch+"/asked"), r.exists(scratch+"/child-asked"))
	}
	requireGone(t, "the process in a group of its own", r.pidIn(scratch+"/child-pid"))
}

// A script is run by the command interpreter, which receives the break
// event together with the program it is running. This measures what the
// interpreter then does (ADR 0014): whether it ends within the grace period
// and whether it goes on with the rest of the script.
func TestStopOfAScript(t *testing.T) {
	scratch := t.TempDir()
	request := process.Request{
		Script: "@echo off\n\"" + os.Args[0] + "\"\necho the script went on\n",
		Env:    map[string]string{commandVar: "handle:" + scratch + "/asked;touch:" + scratch + "/ready;await:" + scratch + "/never"},
	}
	request.GraceSeconds = seconds(5)
	r := startRunner(t, recorded(t, request))
	r.await(scratch + "/ready")
	asked := time.Now()
	r.stopNow()
	p := r.finish()
	t.Logf("the script ended %s after the stop was asked for: outcome %q, exit code %s, forced: %v, output %q",
		time.Since(asked).Round(time.Millisecond), p.Outcome, describe(p.ExitCode), p.Stop != nil && p.Stop.Forced, content(t, r.dir.StdoutFile()))

	if p.Outcome != process.OutcomeStopped {
		t.Errorf("outcome %q (%s), want stopped", p.Outcome, p.Detail)
	}
	if !r.exists(scratch + "/asked") {
		t.Error("the program that the script was running did not receive the request to stop")
	}
}
