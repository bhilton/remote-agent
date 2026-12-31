//go:build windows

package runner

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bhilton/remote-agent/internal/process"
)

// Check the original spelling without requiring any of these paths to exist.
func TestScriptWorkingDirectory(t *testing.T) {
	for _, tc := range []struct {
		cwd   string
		valid bool
	}{
		{`A:\`, true},
		{`z:/`, true},
		{`C:/work\tests`, true},
		{`\\server\share`, false},
		{`//server/share`, false},
		{`\/server\share`, false},
		{`\\?\UNC\server\share`, false},
		{`\\?\C:\work`, false},
		{`//?/C:/work`, false},
		{`\\.\C:\work`, false},
		{`\\?\Volume{00000000-0000-0000-0000-000000000000}\`, false},
		{`1:\work`, false},
		{`C:`, false},
		{`C:work`, false},
		{`\work`, false},
	} {
		cmd, err := command(`C:\state`, &process.RequestRecord{ScriptFile: "script.bat", Cwd: tc.cwd})
		if tc.valid {
			if err != nil || cmd == nil {
				t.Errorf("cwd %q: want script command, got %v, %v", tc.cwd, cmd, err)
			}
		} else if cmd != nil || err == nil || !strings.Contains(err.Error(), "drive-letter") {
			t.Errorf("cwd %q: want drive-letter error and no command, got %v, %v", tc.cwd, cmd, err)
		}
	}
}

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
	}
	return 0, false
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
	writeFile(ready, "")
	var message windowMessage
	for windows.IsWindow(windows.HWND(window)) {
		if got, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0); int32(got) <= 0 {
			break
		}
		_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
	return closedExit
}

// A program with a window is asked to stop by a close message to that
// window (ADR 0014). The stand-in ignores the break event, so that its end
// shows what the close message alone does.
//
// This is also the test for how the runner reads the members of its job
// object: when that list came back empty, no window was asked to close and
// the program was ended by force after the grace period.
func TestStopClosesTheWindowsOfTheTree(t *testing.T) {
	scratch := t.TempDir()
	request := standIn("ignore:" + scratch + "/asked;window:" + scratch + "/ready")
	request.GraceSeconds = seconds(20)
	r := startRunner(t, recorded(t, request))
	r.await(scratch + "/ready")
	if problem := content(t, scratch+"/ready"); strings.HasPrefix(problem, windowFailed) {
		t.Skipf("this machine does not let a test open a window: %s", problem)
	}
	asked := time.Now()
	r.stopNow()
	p := r.finish()
	t.Logf("the program with a window ended %s after the stop was asked for", time.Since(asked).Round(time.Millisecond))

	requireStopped(t, p, process.OutcomeStopped, process.StopClient, false)
	if p.ExitCode == nil || *p.ExitCode != closedExit {
		t.Errorf("exit code %s, want %d, with which the stand-in ends when its window is closed", describe(p.ExitCode), closedExit)
	}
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

const matchingSteps = "exit:1"
const matchingCode = 1

type delayedWaitTree struct {
	*tree
	publish func()
}

func (t delayedWaitTree) kill() error {
	err := t.tree.kill()
	t.publish()
	return err
}

// Even a voluntary exit with the job's termination code is conclusive
// when the command handle was signalled before force.
func TestStopWithDelayedWindowsWait(t *testing.T) {
	r := zeroGraceRun(t)
	cmd := standInCommand(matchingSteps)
	prepareTree(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	job, err := newTree(cmd, false)
	if err != nil {
		t.Fatal(err)
	}
	defer job.close()
	waited := cmd.Wait()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != matchingCode {
		t.Fatalf("stand-in exit: %v", waited)
	}
	exited := make(chan exit, 1)
	tree := delayedWaitTree{job, func() { exited <- exit{err: waited} }}
	event := r.stop(process.StopClient, now(), cmd, exited, tree)
	if event.ExitCode == nil || *event.ExitCode != matchingCode {
		t.Fatalf("exit code %s, want %d", describe(event.ExitCode), matchingCode)
	}
}
