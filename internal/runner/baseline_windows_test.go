package runner

import (
	"golang.org/x/sys/windows"
	"os/exec"
)

// Observe the existing start immediately before newTree creates the job.
func createSuspended(cmd *exec.Cmd, _ windows.Handle) (*windows.ProcessInformation, error) {
	prepareTree(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := uint32(cmd.Process.Pid)
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, err
	}
	cmd.Process.Release()
	return &windows.ProcessInformation{Process: h, ProcessId: pid}, nil
}
