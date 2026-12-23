//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bhilton/remote-agent/client"
)

// The environment guarantees the assignment across actual requests.
// Confirmation describes a new kernel session independently of the API.
type rebootCase struct {
	url, revision, target, evidence string
	socket                          string
	tls                             *tls.Config
	workload                        client.StartRequest
	requestReboot                   func(context.Context) (rejected bool, err error)
	confirm                         func(context.Context) (rebootObservation, error)
	recovery, request               time.Duration
}

type rebootObservation struct {
	confirmed bool
	evidence  string
	// Empty means continuity is uncertain. A different assignment is known reassignment.
	target         string
	representative bool
}

type rebootResult struct {
	classification, identity, process, reason, evidence string
	evidenceErr                                         error
}

var recoveryLimit = limitFlag("recovery")

type rebootRun struct {
	rebootCase
	graceful bool
	result   rebootResult
	file     *os.File
	journal  sync.Mutex
	start    time.Time
	attempts int
	api      *client.Client
}

func (c rebootCase) run(ctx context.Context) rebootResult {
	c.request = allowance(c.request).or(requestLimit.or(10 * time.Second))
	c.recovery = allowance(c.recovery).or(recoveryLimit.or(5 * time.Minute))
	r := rebootRun{rebootCase: c, start: time.Now(), result: rebootResult{
		evidence: c.evidence, identity: "unverified", process: "unverified", reason: "unverified", classification: "inconclusive",
	}}
	file, err := os.OpenFile(c.evidence, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		r.result.classification = "infrastructure_error"
		r.result.evidenceErr = err
		return r.result
	}
	r.file = file
	r.execute(ctx)
	return r.finish()
}

func (r *rebootRun) record(event string, fields map[string]any) bool {
	if r.result.evidenceErr != nil {
		return false
	}
	fields["attempts"] = r.attempts
	r.result.evidenceErr = r.appendEvent(event, fields)
	return r.result.evidenceErr == nil
}

// Lima completion can arrive during any recovery observation.
func (r *rebootRun) appendEvent(event string, fields map[string]any) error {
	r.journal.Lock()
	defer r.journal.Unlock()
	fields["event"] = event
	fields["time"] = time.Now().UTC()
	fields["elapsed"] = time.Since(r.start).String()
	return json.NewEncoder(r.file).Encode(fields)
}

func (r *rebootRun) finish() rebootResult {
	res := &r.result
	// A later outage or journal failure cannot erase an observed violation.
	if res.identity == "failed" || res.process == "failed" || res.reason == "failed" {
		res.classification = "failed"
	}
	r.record("result", map[string]any{
		"classification": res.classification,
		"identity":       res.identity,
		"process":        res.process,
		"reason":         res.reason,
	})
	res.evidenceErr = errors.Join(res.evidenceErr, r.file.Close())
	if res.evidenceErr != nil && res.classification != "failed" {
		res.classification = "infrastructure_error"
	}
	return *res
}

func (r *rebootRun) execute(ctx context.Context) {
	if !r.record("case", map[string]any{
		"case":       "full reboot",
		"simulated":  true,
		"target":     r.target,
		"revision":   r.revision,
		"request_id": r.workload.RequestID,
		"expected":   "finished, interrupted, boot ID changed when available",
	}) {
		return
	}
	if r.target == "" {
		r.record("assignment unknown", map[string]any{})
		return
	}
	validWork := r.workload.RequestID != "" && (len(r.workload.Argv) != 0) != (r.workload.Script != "")
	mutualTLS := strings.HasPrefix(r.url, "https://") && r.tls != nil && len(r.tls.Certificates) > 0 &&
		(!r.tls.InsecureSkipVerify || r.tls.VerifyConnection != nil)
	if r.revision == "" || r.requestReboot == nil || r.confirm == nil || !validWork || !mutualTLS {
		r.result.classification = "infrastructure_error"
		r.record("invalid setup", map[string]any{})
		return
	}
	api, err := r.newClient()
	if err != nil {
		r.result.classification = "infrastructure_error"
		r.record("client setup failed", map[string]any{})
		return
	}
	r.api = api
	before := r.initialAgent(ctx)
	if before == nil {
		return
	}
	if !guestReady(before) {
		r.result.classification = "infrastructure_error"
		return
	}
	id := r.startWork(ctx, before.InstanceID)
	if id == "" || ctx.Err() != nil || !r.record("disruption_requested", map[string]any{"action": "full reboot", "recovery": r.recovery.String()}) {
		return
	}

	recovery, cancel := context.WithTimeout(ctx, r.recovery)
	defer cancel()
	o, ok := r.disrupt(recovery)
	if !ok {
		return
	}
	after, ok := rebootRead(recovery, r, "recovered agent", true, api.Agent)
	if !ok {
		return
	}
	if !r.compareBoot(before, after) {
		return
	}
	p, ok := r.lookup(recovery, id, true)
	if ok {
		r.judge(p, id, o.representative)
	}
}

func (r *rebootRun) initialAgent(ctx context.Context) *client.AgentInfo {
	before, ok := rebootRead(ctx, r, "initial agent", false, r.api.Agent)
	if !ok || !r.record("initial", map[string]any{"boot_id": before.BootID, "agent": before}) {
		return nil
	}
	return before
}

func (r *rebootRun) lookup(ctx context.Context, id string, recovering bool) (*client.Process, bool) {
	return rebootRead(ctx, r, "lookup", recovering, func(ctx context.Context) (*client.Process, error) {
		return r.api.Process(ctx, id, client.ProcessOptions{})
	})
}

func (r *rebootRun) startWork(ctx context.Context, instanceID string) string {
	r.workload.ExpectedInstanceID = instanceID
	w := observe(ctx, time.Now(), *processLimit, processTimeout)
	defer w.cancel()
	// Each remote observation opens a new TLS connection.
	w.pause = time.Second
	var created bool
	p, ok := rebootRead(w.ctx, r, "submit", false, func(ctx context.Context) (*client.Process, error) {
		p, newProcess, err := r.api.StartProcess(ctx, r.workload, client.ProcessOptions{})
		created = newProcess
		return p, err
	})
	if !ok {
		return ""
	}
	id := p.ID
	for {
		if !r.record("workload", map[string]any{"process_id": p.ID, "request_id": p.RequestID, "state": p.State, "created": created}) {
			return ""
		}
		if !created || p.ID == "" || p.ID != id || p.RequestID != r.workload.RequestID || p.State == client.StateFinished {
			r.result.classification = "infrastructure_error"
			return ""
		}
		if w.expired() {
			return ""
		}
		if p.State == client.StateRunning {
			return id
		}
		if !w.next() {
			return ""
		}
		p, ok = r.lookup(w.ctx, id, false)
		if !ok {
			return ""
		}
	}
}

func (r *rebootRun) disrupt(ctx context.Context) (rebootObservation, bool) {
	if ctx.Err() != nil {
		return rebootObservation{}, false
	}
	// A lost acknowledgement must leave room for independent confirmation.
	action, cancel := context.WithTimeout(ctx, r.request)
	rejected, err := r.requestReboot(action)
	if err == nil {
		err = action.Err()
	}
	cancel()
	reply := "acknowledged"
	if rejected {
		reply = "rejected"
		r.result.classification = "infrastructure_error"
	} else if err != nil {
		reply = "uncertain"
	}
	if !r.record("action", map[string]any{"reply": reply, "error": diagnostic(err)}) || rejected || ctx.Err() != nil {
		return rebootObservation{}, false
	}
	o, err := r.confirm(ctx)
	if o.target != "" && o.target != r.target {
		r.result.classification = "infrastructure_error"
	}
	ok := r.record("confirmation", map[string]any{
		"confirmed":      o.confirmed,
		"target":         o.target,
		"representative": o.representative,
		"evidence":       boundedObservation(o.evidence),
		"error":          diagnostic(err),
	})
	return o, ok && ctx.Err() == nil && err == nil && o.confirmed && strings.TrimSpace(o.evidence) != "" && o.target == r.target
}

func (r *rebootRun) judge(p *client.Process, id string, representative bool) {
	res := &r.result
	sameProcess := p.ID == id && p.RequestID == r.workload.RequestID
	valid := p.Outcome == client.OutcomeInterrupted && p.ExitCode == nil && strings.TrimSpace(p.Detail) != ""
	if r.graceful && p.Outcome == client.OutcomeExited {
		// Only this gated helper has these expected shutdown exits. Neither
		// code establishes that an orderly shutdown occurred.
		valid = p.ExitCode != nil && (*p.ExitCode == 143 || *p.ExitCode == 137) && p.InterruptReason == ""
		if sameProcess {
			res.reason = "not_applicable"
		}
	}
	if sameProcess && p.State == client.StateFinished && p.FinishedAt != nil && valid {
		res.process = "passed"
	} else {
		res.process = "failed"
	}
	// Another process cannot establish why the original was interrupted.
	if sameProcess && p.Outcome == client.OutcomeInterrupted {
		want := client.InterruptRunnerLost
		if res.identity == "changed" {
			want = client.InterruptReboot
		}
		if p.InterruptReason == "" || (representative && p.InterruptReason != want) {
			res.reason = "failed"
		} else if representative {
			res.reason = "passed"
		}
	}
	if representative && res.process == "passed" && res.identity != "failed" && (res.reason == "passed" || res.reason == "not_applicable") {
		res.classification = "passed"
	}
	r.record("settlement", map[string]any{
		"process_id":       p.ID,
		"request_id":       p.RequestID,
		"state":            p.State,
		"outcome":          p.Outcome,
		"exit_code":        p.ExitCode,
		"finished_at":      p.FinishedAt,
		"detail":           boundedObservation(p.Detail),
		"interrupt_reason": p.InterruptReason,
	})
}

func (r *rebootRun) compareBoot(before, after *client.AgentInfo) bool {
	switch {
	case before.BootID == "" || after.BootID == "":
	case before.BootID == after.BootID:
		r.result.identity = "failed"
	default:
		r.result.identity = "changed"
	}
	return r.record("recovered", map[string]any{"boot_id": after.BootID, "identity": r.result.identity})
}
