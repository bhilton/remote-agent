//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

// Complete the work before shutdown so recovery requires no inference
// about which invocation settled an unfinished process.
func (r *rehearsal) serviceBoot(setup, ctx, cleanup context.Context, d *delivery) (err error) {
	r.dir = "/var/lib/boot-" + r.workload.RequestID
	r.unit = "boot-" + r.workload.RequestID + ".service"
	r.marker = rand.Text()
	r.workload.Argv = helperSteps(r.dir+"/testprog", 0, "mark:"+r.dir+"/runs", "out:retained", "exit:6")
	if !r.record("case", map[string]any{"case": "enabled service boot", "simulated": !r.realGuest, "target": r.target, "revision": d.revision, "sha256": d.sums, "directory": r.dir, "unit": r.unit, "request_id": r.workload.RequestID, "marker": r.marker, "expected": "automatic startup, retained exit 6 and output, one execution"}) {
		return r.result.evidenceErr
	}
	defer func() {
		end, cancel := context.WithTimeout(cleanup, shutdown.or(15*time.Second))
		defer cancel()
		e := r.cleanBootUnit(end)
		r.record("cleanup", map[string]any{"unit": r.unit, "directory": r.dir, "error": diagnostic(e)})
		err = errors.Join(err, e, r.result.evidenceErr)
	}()
	if err = r.installBootUnit(setup, d); err != nil {
		return err
	}
	before, id, err := r.checkServiceBoot(setup, nil, "")
	if err != nil {
		return err
	}
	probe := map[string]any{"invocation": r.invocation, "pid": r.pid}
	if err = r.orderlyProbe(setup, ":", probe); err != nil {
		return err
	}
	if !r.record("probe", probe) {
		return r.result.evidenceErr
	}
	return r.restart(ctx, time.Time{}, d, before, id)
}

func (r *rehearsal) checkServiceBoot(ctx context.Context, before *client.AgentInfo, id string) (info *client.AgentInfo, processID string, err error) {
	listen, err := r.bootListener(ctx)
	if err != nil {
		return nil, "", err
	}
	if before != nil {
		r.socket += "-boot"
	}
	stop, err := r.recoveryForward(ctx, listen.Address)
	if err != nil {
		r.untrusted = errors.Is(err, limavm.ErrTrust)
		return nil, "", err
	}
	defer func() {
		e := stop()
		r.untrusted = r.untrusted || errors.Is(e, limavm.ErrTrust)
		err = errors.Join(err, e)
	}()
	r.url = "https://" + listen.Address
	r.api, err = r.newClient()
	if err != nil {
		return nil, "", err
	}
	agent, ok := rebootRead(ctx, r.rebootRun, "service agent", before != nil, r.api.Agent)
	if !ok || !matchesGuestAgent(agent, listen) || agent.BootID == "" {
		return nil, "", errors.New("cannot bind authenticated agent to service")
	}
	if before == nil {
		if !r.record("initial", map[string]any{"agent": agent}) {
			return nil, "", r.result.evidenceErr
		}
	} else if !r.compareBoot(before, agent) || r.result.identity != "changed" {
		return nil, "", errors.New("cannot establish agent boot change")
	}
	if err = r.verifyBootUnit(ctx); err != nil {
		return nil, "", err
	}
	processID, err = r.checkBootWork(ctx, id, agent.InstanceID, guestReady(agent))
	if err != nil {
		return nil, "", err
	}
	if err = r.verifyBootUnit(ctx); err != nil {
		return nil, "", err
	}
	if before != nil {
		r.observedProcess = true
		r.result.process, r.result.reason, r.result.classification = "passed", "not_applicable", "passed"
	}
	return agent, processID, nil
}

func (r *rehearsal) checkBootWork(ctx context.Context, id, instanceID string, ready bool) (string, error) {
	if id != "" {
		p, ok := rebootRead(ctx, r.rebootRun, "retained process", true, func(ctx context.Context) (*client.Process, error) {
			return r.api.Process(ctx, id, client.ProcessOptions{IncludeOutput: true})
		})
		if !ok {
			return "", errors.New("cannot recover retained process")
		}
		r.recordBootProcess("lookup", p, nil)
		if err := r.checkRetained(ctx, "lookup", p, id); err != nil {
			return "", err
		}
		if err := r.verifyBootUnit(ctx); err != nil {
			return "", err
		}
	} else {
		if !ready {
			return "", errors.New("service unavailable for initial command")
		}
		// The retained replay after reboot must match the original fingerprint.
		r.workload.ExpectedInstanceID = instanceID
	}
	p, err := r.bootSubmit(ctx, r.workload, id == "")
	if err != nil {
		return "", err
	}
	if err = r.checkRetained(ctx, "submission", p, id); err != nil {
		return "", err
	}
	if id != "" {
		if err = r.verifyBootUnit(ctx); err != nil {
			return "", err
		}
		if !ready {
			return "", errors.New("service unavailable for fresh command after recovery")
		}
		fresh := client.StartRequest{ExpectedInstanceID: instanceID, RequestID: rand.Text(), Argv: helperSteps(r.dir+"/testprog", 0, "exit:0")}
		other, err := r.bootSubmit(ctx, fresh, true)
		if err != nil {
			return "", err
		}
		if other.ID == id || other.Outcome != client.OutcomeExited || other.State != client.StateFinished || other.ExitCode == nil || *other.ExitCode != 0 {
			r.result.classification = "failed"
			return "", errors.New("fresh work failed")
		}
	}
	return p.ID, nil
}

func (r *rehearsal) bootSubmit(ctx context.Context, request client.StartRequest, wantCreated bool) (*client.Process, error) {
	if !r.record("submission_intent", map[string]any{"request_id": request.RequestID, "expect_created": wantCreated}) {
		return nil, r.result.evidenceErr
	}
	// Even a lost reply may mean the command ran. Never retry this POST.
	opts := client.ProcessOptions{Wait: true, IncludeOutput: true}
	var created bool
	p, ok := rebootRead(ctx, r.rebootRun, "submit", false, func(ctx context.Context) (*client.Process, error) {
		var p *client.Process
		var err error
		p, created, err = r.api.StartProcess(ctx, request, opts)
		e, apiError := errors.AsType[*client.Error](err)
		if r.confirmed && (errors.Is(err, invalidReply) || !wantCreated && apiError && e.StatusCode == 409 && e.Code == "request_id_reused") {
			r.result.classification = "failed"
		}
		return p, err
	})
	if !ok {
		return nil, errors.New("submission reply unavailable")
	}
	r.recordBootProcess("submission", p, &created)
	// The validated OpenAPI response permits only 200 and 201 for success.
	if p.ID == "" || p.RequestID != request.RequestID || created != wantCreated {
		r.result.classification = "failed"
		return nil, errors.New("submission identity or creation mismatch")
	}
	return p, r.result.evidenceErr
}

func (r *rehearsal) recordBootProcess(op string, p *client.Process, created *bool) {
	fields := map[string]any{"id": boundedObservation(p.ID), "request_id": boundedObservation(p.RequestID), "state": p.State, "outcome": p.Outcome, "exit_code": p.ExitCode, "finished_at": p.FinishedAt}
	if created != nil {
		fields["created"] = *created
	}
	if p.Stdout != nil {
		fields["stdout"] = boundedObservation(string(p.Stdout.Data))
		fields["more"] = p.Stdout.More
	}
	r.record(op, fields)
}

func (r *rehearsal) checkRetained(ctx context.Context, op string, p *client.Process, id string) error {
	if p.ID == "" || id != "" && p.ID != id || p.RequestID != r.workload.RequestID || p.State != client.StateFinished || p.FinishedAt == nil || p.Outcome != client.OutcomeExited || p.ExitCode == nil || *p.ExitCode != 6 || p.Stdout == nil || string(p.Stdout.Data) != "retained" || p.Stdout.More {
		r.result.process = "failed"
		return fmt.Errorf("%s: unexpected retained process or output", op)
	}
	marks, err := r.retrySSH(ctx, "execution marker", r.rootScript(`cat "$d/runs"`))
	r.record("execution_marker", map[string]any{"operation": op, "marks": boundedObservation(marks), "error": diagnostic(err)})
	if err != nil {
		return err
	}
	if marks != "run" {
		r.result.process = "failed"
		return errors.New("expected one execution marker")
	}
	return r.result.evidenceErr
}
