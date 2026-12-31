package runner

import (
	"errors"
	"os"
	"strconv"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bhilton/remote-agent/internal/process"
)

// Deny accounting throughout grace, then restore observation after real force.
type restrictedJob struct {
	*tree
	observer *tree
}

// Never send a break event to the test driver's shared console.
func (*restrictedJob) requestStop() error { return nil }

func (j *restrictedJob) kill() error {
	err := j.tree.kill()
	j.tree = j.observer
	return err
}

// A kept job has no kill-on-close backstop. If a failed query looks like
// an empty job after the command exits, a child can survive the stop.
func TestStopWithDeniedJobAccounting(t *testing.T) {
	for reason, outcome := range map[string]string{
		process.StopClient:  process.OutcomeStopped,
		process.StopTimeout: process.OutcomeTimedOut,
	} {
		t.Run(reason, func(t *testing.T) {
			base := t.TempDir()
			child := base + "/child-pid"
			steps := "spawn:pid:" + child + "|await:" + base + "/never;await:" + child + ";exit:21"
			request := standIn(steps)
			request.GraceSeconds = seconds(1)
			request.LeftoverChildren = process.LeftoverKeep
			r := stopRun(t, request)
			cmd := standInCommand(steps)
			prepareTree(cmd)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			job, err := newTree(cmd, r.request.KeepsLeftovers())
			if err != nil {
				t.Fatal(err)
			}
			defer job.close()
			defer func() {
				_ = job.kill()
				if !waitGone(job, killWait) {
					t.Error("test job failed to drain")
				}
			}()
			r.record(process.Started(now(), cmd.Process.Pid, os.Getpid()))
			exited := make(chan exit, 1)
			exited <- exit{err: cmd.Wait()}
			if cmd.ProcessState.ExitCode() != 21 || job.count() != 1 {
				t.Fatal("expected command exit 21 with one live child")
			}

			pid, err := strconv.Atoi(content(t, child))
			if err != nil {
				t.Fatal(err)
			}

			const jobObjectTerminate = 0x0008
			var handle windows.Handle
			self := windows.CurrentProcess()
			if err := windows.DuplicateHandle(self, job.job, self, &handle, jobObjectTerminate, false, 0); err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(handle)
			restricted := &restrictedJob{&tree{job: handle, command: job.command}, job}
			var accounting jobAccounting
			err = restricted.query(windows.JobObjectBasicAccountingInformation, unsafe.Pointer(&accounting), unsafe.Sizeof(accounting))
			if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Fatalf("expected denied accounting, got %v", err)
			}

			r.record(r.stop(reason, now(), cmd, exited, restricted))
			if job.alive() {
				t.Error("child survived stop")
			}
			p, err := r.dir.Load()
			if err != nil {
				t.Fatal(err)
			}
			requireStopped(t, p, outcome, reason, true)
			requireGone(t, "the child", pid)
			if p.ExitCode == nil || *p.ExitCode != 21 {
				t.Errorf("exit code %s, want 21", describe(p.ExitCode))
			}
		})
	}
}
