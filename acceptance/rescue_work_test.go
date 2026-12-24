//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/bhilton/remote-agent/client"
)

// The host retains the exact submission across guest switches. The rescue
// agent must reject it even though it has no record of the request.
type rescueJob struct {
	phase   string
	request client.StartRequest
	id      string
}

func (r *rescueRun) lifecycle(ctx context.Context) error {
	const normal, recovery = client.BootModeNormal, client.BootModeRecovery
	for _, mode := range []string{normal, recovery} {
		if err := r.visit(ctx, mode, func() error { return r.install(ctx, mode) }); err != nil {
			return err
		}
	}

	var original, rescue rescueJob
	var logPath, logSHA string
	blocked := func(instance string) error {
		probe := r.newJob(instance, "blocked")
		return r.expectRefusal(ctx, probe.request, http.StatusServiceUnavailable, "request_index_incomplete")
	}
	if err := r.visit(ctx, normal, func() error {
		if err := r.withAgent(ctx, normal, true, func(instance string) error {
			original = r.newJob(instance, "normal")
			return r.runHelper(ctx, &original)
		}); err != nil {
			return err
		}
		var err error
		logPath, logSHA, err = r.damage(ctx, original.id)
		if err != nil {
			return err
		}
		return r.withAgent(ctx, normal, false, blocked)
	}); err != nil {
		return err
	}

	if err := r.visit(ctx, recovery, func() error {
		return r.withAgent(ctx, recovery, true, func(instance string) error {
			if err := r.expectRefusal(ctx, original.request, http.StatusConflict, "agent_instance_changed"); err != nil {
				return err
			}
			if err := r.readEvidence(ctx, logPath, logSHA); err != nil {
				return err
			}
			output := r.base + "/normal/state/processes/" + original.id + "/stdout.log"
			if err := r.readEvidence(ctx, output, fmt.Sprintf("%x", sha256.Sum256([]byte(original.phase)))); err != nil {
				return err
			}
			if err := r.oneExecution(ctx, original); err != nil {
				return err
			}
			rescue = r.newJob(instance, "recovery")
			return r.runHelper(ctx, &rescue)
		})
	}); err != nil {
		return err
	}

	if err := r.visit(ctx, normal, func() error {
		if err := r.withAgent(ctx, normal, false, blocked); err != nil {
			return err
		}
		if err := r.repair(ctx, original.id); err != nil {
			return err
		}
		if err := r.withAgent(ctx, normal, true, func(instance string) error {
			if err := r.lookupHelper(ctx, original); err != nil {
				return err
			}
			fresh := r.newJob(instance, "repaired")
			return r.runHelper(ctx, &fresh)
		}); err != nil {
			return err
		}
		return r.cleanupService(ctx, normal)
	}); err != nil {
		return err
	}

	return r.visit(ctx, recovery, func() error {
		if err := r.withAgent(ctx, recovery, true, func(string) error {
			if err := r.lookupHelper(ctx, rescue); err != nil {
				return err
			}
			return r.oneExecution(ctx, original)
		}); err != nil {
			return err
		}
		return r.cleanupService(ctx, recovery)
	})
}

// Close each tunnel before changing the service or shutting down its guest.
func (r *rescueRun) withAgent(ctx context.Context, mode string, complete bool, work func(string) error) (err error) {
	listen, err := r.bootListener(ctx)
	if err != nil {
		return err
	}
	if err = r.verifyService(ctx, mode); err != nil {
		return err
	}
	stop, err := r.recoveryForward(ctx, listen.Address)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stop()) }()
	r.url = "https://" + listen.Address
	r.api, err = r.newClient()
	if err != nil {
		return err
	}
	var replyErr error
	info, ok := rebootRead(ctx, r.rebootRun, "agent", true, func(ctx context.Context) (*client.AgentInfo, error) {
		info, err := r.api.Agent(ctx)
		replyErr = err
		return info, err
	})
	if !ok {
		return r.replyFailure(replyErr)
	}
	if !matchesGuestAgent(info, listen) {
		r.result.classification = "failed"
		return errors.New("cannot authenticate rescue qualification listener")
	}
	r.record("agent", map[string]any{"target": r.target, "agent": info})
	if err = r.checkRescueAgent(info, mode, complete); err != nil {
		r.result.classification = "failed"
		return err
	}
	if r.result.evidenceErr != nil {
		return r.result.evidenceErr
	}
	if err = work(info.InstanceID); err != nil {
		return err
	}
	return r.verifyBootUnit(ctx)
}

func (r *rescueRun) checkRescueAgent(info *client.AgentInfo, mode string, complete bool) error {
	if info.BootID != "linux:"+r.kernel || info.BootMode != mode || info.OSDistribution != "ubuntu" || info.OSVersion != rescueRelease(mode) ||
		info.InstanceID == "" || r.instances[info.InstanceID] || info.User != "root" || info.Elevated == nil || !*info.Elevated ||
		info.StateDir != r.dir+"/state" || info.Version != "0.0.0-dev" {
		return fmt.Errorf("unexpected %s service identity", mode)
	}
	if info.RequestIndexComplete != complete || info.ProcessContainment != client.ContainmentCgroup || !info.ProcessContainmentAvailable || !info.ProcessCleanupReady {
		return fmt.Errorf("unexpected %s admission state (want request_index_complete=%t and cgroup readiness)", mode, complete)
	}
	if r.instances == nil {
		r.instances = make(map[string]bool)
	}
	r.instances[info.InstanceID] = true
	return nil
}

func (r *rescueRun) newJob(instance, phase string) rescueJob {
	return rescueJob{phase: phase, request: client.StartRequest{RequestID: rand.Text(), ExpectedInstanceID: instance,
		Argv: helperSteps(r.base+"/testprog", 0, "mark:"+r.base+"/runs-"+phase, "out:"+phase, "exit:0")}}
}

// The generic reboot reader reports only success. Preserve whether a
// failed observation received an authenticated response or lost the reply.
func (r *rescueRun) replyFailure(err error) error {
	if err == nil {
		err = errors.New("no response within observation budget")
	}
	// Missing evidence and an unexplained server error cannot by themselves
	// establish that a previously observed command violated its contract.
	e, response := errors.AsType[*client.Error](err)
	if errors.Is(err, invalidReply) || response && e.StatusCode != http.StatusNotFound && e.StatusCode != http.StatusInternalServerError {
		r.result.classification = "failed"
	} else if r.result.classification != "failed" {
		r.result.classification = "inconclusive"
	}
	return err
}

// Every POST is attempted exactly once, even after an ambiguous disconnect.
func (r *rescueRun) submitRescue(ctx context.Context, req client.StartRequest, expect string) (*client.Process, bool, error) {
	if !r.record("submission_intent", map[string]any{"request_id": req.RequestID, "expected_instance_id": req.ExpectedInstanceID, "expect": expect}) {
		return nil, false, r.result.evidenceErr
	}
	attempt, cancel := context.WithTimeout(ctx, r.request)
	defer cancel()
	r.attempts++
	p, created, err := r.api.StartProcess(attempt, req, client.ProcessOptions{Wait: true, IncludeOutput: true})
	if err == nil {
		r.recordBootProcess("submission", p, &created)
	} else {
		r.record("submission_error", map[string]any{"request_id": req.RequestID, "error": diagnostic(err)})
	}
	return p, created, err
}

func (r *rescueRun) runHelper(ctx context.Context, job *rescueJob) error {
	p, created, err := r.submitRescue(ctx, job.request, "created")
	if err != nil {
		return r.replyFailure(err)
	}
	if !created || p.ID == "" {
		r.result.classification = "failed"
		return errors.New("missing fresh process identity")
	}
	job.id = p.ID
	return r.checkHelper(ctx, *job, p)
}

func (r *rescueRun) lookupHelper(ctx context.Context, job rescueJob) error {
	var replyErr error
	p, ok := rebootRead(ctx, r.rebootRun, "retained process", false, func(ctx context.Context) (*client.Process, error) {
		p, err := r.api.Process(ctx, job.id, client.ProcessOptions{IncludeOutput: true})
		replyErr = err
		return p, err
	})
	if !ok {
		return r.replyFailure(replyErr)
	}
	r.recordBootProcess("lookup", p, nil)
	return r.checkHelper(ctx, job, p)
}

func (r *rescueRun) checkHelper(ctx context.Context, job rescueJob, p *client.Process) error {
	if p.ID != job.id || p.RequestID != job.request.RequestID || p.State != client.StateFinished || p.FinishedAt == nil ||
		p.Outcome != client.OutcomeExited || p.ExitCode == nil || *p.ExitCode != 0 || p.Stdout == nil || string(p.Stdout.Data) != job.phase || p.Stdout.More {
		r.result.classification = "failed"
		return fmt.Errorf("unexpected %s process or output", job.phase)
	}
	return r.oneExecution(ctx, job)
}

func (r *rescueRun) oneExecution(ctx context.Context, job rescueJob) error {
	// The two process lists cannot detect duplicates across independent roots.
	script := r.cacheGuard() + `if test -e "$b/runs-blocked"; then echo blocked; exit 0; fi
marker="$b/runs-` + job.phase + `"
if test -e "$marker"; then cat "$marker"; else echo missing; fi`
	mark, err := r.command(ctx, r.rootScript(script), nil)
	if err != nil {
		return err
	}
	if mark != "run" {
		r.result.classification = "failed"
		return fmt.Errorf("expected one %s execution, got marker %q", job.phase, boundedObservation(mark))
	}
	r.record("execution_marker", map[string]any{"request_id": job.request.RequestID, "phase": job.phase, "count": 1})
	return r.result.evidenceErr
}

func (r *rescueRun) expectRefusal(ctx context.Context, req client.StartRequest, status int, code string) error {
	_, _, err := r.submitRescue(ctx, req, code)
	if err == nil {
		r.result.classification = "failed"
		return fmt.Errorf("submission accepted, expected HTTP %d %s", status, code)
	}
	if e, ok := errors.AsType[*client.Error](err); !ok || e.StatusCode != status || e.Code != code {
		return r.replyFailure(err)
	}
	return r.result.evidenceErr
}

func (r *rescueRun) readEvidence(ctx context.Context, path, want string) error {
	attempt, cancel := context.WithTimeout(ctx, r.request)
	defer cancel()
	r.attempts++
	file, err := r.api.ReadFile(attempt, path, client.ReadFileOptions{})
	if err != nil {
		return r.replyFailure(err)
	}
	sum := sha256.New()
	n, err := io.Copy(sum, file)
	if err = errors.Join(err, file.Close(), attempt.Err()); err != nil {
		return r.replyFailure(err)
	}
	got := fmt.Sprintf("%x", sum.Sum(nil))
	r.record("evidence", map[string]any{"path": path, "bytes": n, "sha256": got, "expected_sha256": want})
	if n == 0 || got != want {
		r.result.classification = "failed"
		return fmt.Errorf("missing or altered evidence at %s", path)
	}
	return r.result.evidenceErr
}
