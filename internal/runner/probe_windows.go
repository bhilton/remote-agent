package runner

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Each detached runner handles just one command. Read waited only after receiving exited.
var waited, forced, dispatched, startedGrace, expired, observed time.Time

func probeWait(cmd *exec.Cmd) error {
	err := cmd.Wait()
	waited = time.Now()
	if os.Getenv("STOP_PROBE") == "wait" {
		time.Sleep(1500 * time.Millisecond)
	}
	return err
}
func (r *run) reportProbe(cmd *exec.Cmd, ended bool, state uint32, err error) {
	if cmd.ProcessState == nil {
		fmt.Fprintln(r.log, "missing process state")
		return
	}
	usage := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	fmt.Fprintf(r.log, "dispatch=%d grace=%d timer=%d observed=%d ended=%t osState=%d err=%v kill=%d osExit=%d wait=%d actual=%d\n", dispatched.UnixMilli(), startedGrace.UnixMilli(), expired.UnixMilli(), observed.UnixMilli(), ended, state, err, forced.UnixMilli(), usage.ExitTime.Nanoseconds()/1e6, waited.UnixMilli(), cmd.ProcessState.ExitCode())
}
func probeHandle(pid int) (func(), func() (uint32, error)) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return func() {}, func() (uint32, error) { return 0, err }
	}
	return func() { windows.CloseHandle(h) }, func() (uint32, error) { return windows.WaitForSingleObject(h, 0) }
}
