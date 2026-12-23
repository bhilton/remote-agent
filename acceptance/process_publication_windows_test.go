package acceptance

import (
	"path/filepath"
	"testing"

	"github.com/bhilton/remote-agent/client"
	"golang.org/x/sys/windows"
)

// TestStopDuringRecordPublication holds the access Windows uses to rename a
// record. The new name is visible before that handle closes, an interval
// simultaneous HTTP requests only occasionally hit.
func TestStopDuringRecordPublication(t *testing.T) {
	covers(t, "PROC-5", "ADR 0029")
	t.Parallel()
	agent := startAgent(t)
	started := startProcess(t, agent, client.StartRequest{
		ExpectedInstanceID: agent.InstanceID,
		Argv:               steps("await:" + newGate(t).path),
		GraceSeconds:       client.Seconds(0),
	})
	waitRunning(t, agent, started.ID)

	path := filepath.Join(agent.StateDir, "processes", started.ID, "request.json")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	stopping := stopProcess(t, agent, started.ID)
	finished := waitFinished(t, agent, started.ID)
	requireStopped(t, finished, client.OutcomeStopped, client.StopReasonClient, true)
	if stopping.Stop == nil || !finished.Stop.RequestedAt.Equal(stopping.Stop.RequestedAt) {
		t.Errorf("stop changed from %+v to %+v", stopping.Stop, finished.Stop)
	}
}
