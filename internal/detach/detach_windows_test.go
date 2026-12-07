//go:build windows

package detach

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// utf8CodePage is the Windows code page number of UTF-8.
	utf8CodePage = 65001
	// nonASCIIName is a file name that only comes out right when the command
	// interpreter reads its script file as UTF-8.
	nonASCIIName = "wörk-日本.txt"
)

// interruptSignals is how Go delivers Ctrl+C and Ctrl+Break.
var interruptSignals = []os.Signal{os.Interrupt}

// breakOwnConsole sends a break event to every process attached to the
// caller's console, which is what Ctrl+Break in that console does.
func breakOwnConsole() error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0)
}

// describeSelf reports whether the runner has a console and which code pages
// it starts with.
func describeSelf() map[string]any {
	input, inputErr := windows.GetConsoleCP()
	output, outputErr := windows.GetConsoleOutputCP()
	return map[string]any{
		"pid":               os.Getpid(),
		"console_input_cp":  input,
		"console_output_cp": output,
		"console_errors":    fmt.Sprint(inputErr, outputErr),
	}
}

// runnerWork runs a batch file through the command interpreter twice: once
// with the console as the runner got it, and once after switching the
// runner's console to UTF-8. The batch file is UTF-8 and creates a file with
// a name outside ASCII.
func runnerWork(dir string) (map[string]any, error) {
	result := map[string]any{}
	before, err := runBatch(filepath.Join(dir, "before"))
	if err != nil {
		return nil, err
	}
	result["before"] = before
	if err := windows.SetConsoleCP(utf8CodePage); err != nil {
		return nil, fmt.Errorf("SetConsoleCP: %w", err)
	}
	if err := windows.SetConsoleOutputCP(utf8CodePage); err != nil {
		return nil, fmt.Errorf("SetConsoleOutputCP: %w", err)
	}
	after, err := runBatch(filepath.Join(dir, "after"))
	if err != nil {
		return nil, err
	}
	result["after"] = after
	return result, nil
}

// runBatch writes the batch file into dir, runs it there and reports what it
// printed and which files it left.
func runBatch(dir string) (map[string]any, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	script := filepath.Join(dir, "work.bat")
	text := "@echo off\r\necho grüße>\"" + nonASCIIName + "\"\r\necho done\r\n"
	if err := os.WriteFile(script, []byte(text), 0o600); err != nil {
		return nil, err
	}
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	cmd := exec.Command(shell)
	// The command line is given whole. With /s the interpreter removes the
	// outer pair of quotes and takes the rest as it is, which is the one
	// form that works for every path.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c ""` + script + `""`}
	cmd.Dir = dir
	// A failing run is reported and not returned: before the console is
	// switched, the batch file may well fail, and that is a result too.
	output, runErr := cmd.Output()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	content, _ := os.ReadFile(filepath.Join(dir, nonASCIIName))
	return map[string]any{"output": string(output), "files": names, "content": string(content), "error": fmt.Sprint(runErr)}, nil
}

// waitUntilGone reports whether the process ended within the timeout.
func waitUntilGone(pid int, timeout time.Duration) bool {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// There is no such process any more.
		return true
	}
	defer windows.CloseHandle(handle)
	event, err := windows.WaitForSingleObject(handle, uint32(timeout.Milliseconds()))
	return err == nil && event == windows.WAIT_OBJECT_0
}

func requireRunnerWorked(t *testing.T, result map[string]any) {
	t.Helper()
	after, _ := result["after"].(map[string]any)
	if output, _ := after["output"].(string); strings.TrimSpace(output) != "done" {
		t.Errorf("the runner's batch file printed %q, want done", output)
	}
	if content, _ := after["content"].(string); strings.TrimSpace(content) != "grüße" {
		t.Errorf("with a UTF-8 console the batch file did not write %s with the text it was given: %v", nonASCIIName, after)
	}
}

// logOwnJob records whether the test process is itself inside a job object
// and whether that job lets processes leave. This is a fact about the
// machine the tests run on, and it explains the results.
func logOwnJob(t *testing.T) {
	t.Helper()
	member, err := memberOfJob(os.Getpid(), 0)
	if err != nil {
		t.Fatalf("IsProcessInJob: %v", err)
	}
	if !member {
		t.Log("the test process is not in a job object")
		return
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		t.Fatalf("QueryInformationJobObject: %v", err)
	}
	flags := info.BasicLimitInformation.LimitFlags
	mayLeave := flags&(windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK|windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK) != 0
	t.Logf("the test process is in a job object with limit flags %#x; processes may leave it: %v", flags, mayLeave)
}

// requireMembership fails the test when the process is, or is not, a member
// of the job, against what the test expects.
func requireMembership(t *testing.T, what string, pid int, job windows.Handle, want bool) {
	t.Helper()
	member, err := memberOfJob(pid, job)
	if err != nil {
		t.Fatalf("IsProcessInJob for %s: %v", what, err)
	}
	if member != want {
		t.Fatalf("%s (process %d) is a member of the job: %v, want %v", what, pid, member, want)
	}
}

// newJob creates a job object with the given limits. Closing the last handle
// of a job that has the kill-on-close limit ends every process in it, so
// nothing a test put into the job is left behind.
func newJob(t *testing.T, limits uint32) windows.Handle {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatalf("CreateJobObject: %v", err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(job) })
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = limits
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatalf("SetInformationJobObject: %v", err)
	}
	return job
}

// startAgentInJob starts an agent stand-in as a member of the job. The agent
// waits for the marker "go" before it starts its children, so that it is in
// the job by then.
func startAgentInJob(t *testing.T, job windows.Handle) *agentUnderTest {
	t.Helper()
	agent := startAgentStandIn(t, nil, optionWaitGo)
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(agent.cmd.Process.Pid))
	if err != nil {
		t.Fatalf("OpenProcess: %v", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		t.Fatalf("AssignProcessToJobObject: %v", err)
	}
	agent.mark("go")
	return agent
}

// ownConsole gives the agent stand-in a console that the test process is not
// attached to. A break event sent there cannot reach the test itself or the
// shell that runs it.
func ownConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// Killing the agent leaves the runner running, and the runner then still
// does its work: it starts the command interpreter from its own console,
// which has no window. The runner holds no copy of the agent's listening
// socket.
func TestRunnerOutlivesKilledAgent(t *testing.T) {
	logOwnJob(t)
	agent := startAgentStandIn(t, nil, optionListen)
	report := agent.awaitReport()

	if err := agent.cmd.Process.Kill(); err != nil {
		t.Fatalf("killing the agent: %v", err)
	}
	agent.waitExited()
	requirePortFree(t, report.Port)

	result := agent.releaseRunner()
	requireRunnerWorked(t, result)
	var started struct {
		ConsoleOutputCP uint32 `json:"console_output_cp"`
	}
	agent.readJSON("runner.started", &started)
	if started.ConsoleOutputCP == 0 {
		t.Errorf("the runner has no console: %s", agent.read("runner.started"))
	}
	if started.ConsoleOutputCP == utf8CodePage {
		t.Log("the console was UTF-8 from the start, so this run does not show that switching it matters")
	}
}

// When the agent is in a job object that lets processes leave, the runner is
// not in that job, and terminating the job ends the agent and an ordinary
// child but not the runner.
//
// The test process may itself be in a job that nothing can leave, as it is
// on hosted CI. The job made here is then nested in that one, and the runner
// leaves only the inner job, which is the one that gets terminated.
func TestRunnerLeavesJobThatAllowsIt(t *testing.T) {
	logOwnJob(t)
	job := newJob(t, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	agent := startAgentInJob(t, job)
	report := agent.awaitReport()
	// The control: a child started the ordinary way is in the job.
	requireMembership(t, "the plain child", report.PlainPID, job, true)
	requireMembership(t, "the runner", report.RunnerPID, job, false)

	if err := windows.TerminateJobObject(job, 1); err != nil {
		t.Fatalf("TerminateJobObject: %v", err)
	}
	agent.waitExited()
	requireGone(t, "the plain child", report.PlainPID)

	requireRunnerWorked(t, agent.releaseRunner())
}

// When the agent is in a job object that nothing may leave, Start still
// starts the runner and says that it is in a job. Terminating the job then
// ends the runner. That is the limit of detaching on Windows.
func TestRunnerStartsInsideJobThatForbidsLeaving(t *testing.T) {
	logOwnJob(t)
	job := newJob(t, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE)
	agent := startAgentInJob(t, job)
	report := agent.awaitReport()
	requireMembership(t, "the runner", report.RunnerPID, job, true)
	if !report.InJob {
		t.Error("Start does not report that the runner is in a job")
	}

	if err := windows.TerminateJobObject(job, 1); err != nil {
		t.Fatalf("TerminateJobObject: %v", err)
	}
	agent.waitExited()
	requireGone(t, "the runner", report.RunnerPID)
}

// A break event on the agent's console, which is what Ctrl+Break and closing
// the console window cause, does not reach the runner.
func TestConsoleBreakDoesNotReachRunner(t *testing.T) {
	agent := startAgentStandIn(t, ownConsole, optionNotify, optionBreak)
	report := agent.awaitReport()

	// The controls: the agent reports the event, and the plain child, which
	// shares the agent's console and does not handle the event, dies of it.
	agent.await("agent.got-signal")
	requireGone(t, "the plain child", report.PlainPID)

	requireRunnerWorked(t, agent.releaseRunner())
	if agent.has("runner.got-signal") {
		t.Errorf("the runner received %s, which was sent to the agent's console", agent.read("runner.got-signal"))
	}
}
