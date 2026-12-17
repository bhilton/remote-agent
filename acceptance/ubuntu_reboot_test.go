//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

func (r *rehearsal) finishGuest(err error) error {
	if err != nil {
		r.record("error", map[string]any{"error": diagnostic(err)})
		if r.result.classification == "passed" || (r.untrusted && r.result.classification != "failed") {
			r.result.classification = "infrastructure_error"
		}
	}
	if r.graceful {
		r.record("measurement", map[string]any{"measurement": r.measurement})
	}
	if r.nonReturn {
		r.record("findings", map[string]any{"controller": r.result.classification, "rel_2": "inconclusive", "process": r.result.process})
	}
	res := r.finish()
	if res.classification == "passed" {
		return nil
	}
	return errors.Join(fmt.Errorf("%s (identity %s, process %s, reason %s)", res.classification, res.identity, res.process, res.reason), err, res.evidenceErr)
}

func (r *rehearsal) forceVerb() string {
	if r.nonReturn {
		return "stop"
	}
	return "restart"
}

// Only failure to start rules out disruption. Wait independently so an
// unresponsive host command cannot consume the time for independent observations.
func (r *rehearsal) forceAction(ctx context.Context) (bool, error) {
	cmd, out, diag := limavm.Command(ctx, "limactl", r.forceVerb(), "--force", r.target)
	if err := cmd.Start(); err != nil {
		return true, err
	}
	done := make(chan error, 1)
	r.commandDone = done
	go func() {
		err := cmd.Wait()
		reply := "acknowledged"
		if err != nil {
			reply = "uncertain"
		}
		writeErr := r.appendEvent("command", map[string]any{"reply": reply, "error": diagnostic(err), "stdout": boundedObservation(out.String()), "stderr": boundedObservation(diag.String())})
		if writeErr != nil {
			r.cancelRecovery()
		}
		done <- writeErr
	}()
	return false, nil
}

func (r *rehearsal) restart(parent context.Context, until time.Time, d *delivery, before *client.AgentInfo, id string) (err error) {
	if time.Until(until) <= r.recovery {
		return errors.New("helper allowance no longer covers recovery")
	}
	expired := errors.New("recovery window elapsed")
	ctx, cancel := context.WithTimeoutCause(parent, r.recovery, expired)
	defer cancel()
	action := r.forceVerb() + " --force"
	if r.graceful {
		action = gracefulAction
	}
	if !r.record("disruption_requested", map[string]any{"action": action, "instance": r.target, "recovery": r.recovery.String()}) {
		return r.result.evidenceErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.cancelRecovery = cancel
	rejected, err := r.requestReboot(ctx)
	if rejected {
		r.record("action", map[string]any{"reply": "rejected", "error": diagnostic(err)})
		return fmt.Errorf("%s rejected: %v", action, err)
	}
	r.disrupted = true
	r.releaseNeeded = false
	r.launched = false
	r.result.classification = "inconclusive"
	reply := "acknowledged"
	if r.commandDone != nil {
		reply = "pending"
		defer func() {
			if err != nil {
				cancel()
			}
			r.result.evidenceErr = errors.Join(r.result.evidenceErr, <-r.commandDone)
			err = errors.Join(err, r.result.evidenceErr)
		}()
	} else if err != nil {
		reply = "uncertain"
	}
	if !r.record("action", map[string]any{"reply": reply, "error": diagnostic(err)}) {
		return r.result.evidenceErr
	}
	if r.nonReturn {
		return r.observeStop(ctx, expired)
	}
	if err := r.confirmKernel(ctx); err != nil {
		return err
	}
	original := r.unit
	err = r.recoverAgent(ctx, d, before, id)
	if r.graceful && !r.untrusted && ctx.Err() == nil && r.result.evidenceErr == nil {
		err = errors.Join(err, r.observeShutdown(ctx, original))
	}
	if r.graceful && r.measurement != "complete" && r.result.classification == "passed" {
		r.result.classification = "inconclusive"
		if err == nil {
			err = errors.New("incomplete orderly reboot measurement")
		}
	}
	return err
}

// Only the recovery timer can establish the full window. A shorter parent
// deadline also returns DeadlineExceeded but has a different cause.
func (r *rehearsal) observeStop(ctx context.Context, expired error) error {
	stopped := 0
	lastStopped := false
	for delay := time.Second; ctx.Err() == nil; delay = min(10*time.Second, 2*delay) {
		attempt, cancel := context.WithTimeout(ctx, r.request)
		status, err := r.status(attempt)
		if err == nil {
			err = attempt.Err()
		}
		cancel()
		if !r.record("lima_status", map[string]any{"instance": r.target, "status": status, "error": diagnostic(err)}) {
			return r.result.evidenceErr
		}
		if err != nil && !temporaryManagementError(err) {
			r.untrusted = errors.Is(err, limavm.ErrTrust)
			return err
		}
		lastStopped = err == nil && status == "Stopped"
		if lastStopped {
			stopped++
		}
		if stopped > 0 && (status == "Running" || status == "Starting") {
			return fmt.Errorf("guest returned after stopping: %s", status)
		}
		if !rebootPause(ctx, delay) {
			break
		}
	}
	if context.Cause(ctx) != expired {
		return context.Cause(ctx)
	}
	if stopped < 2 || !lastStopped {
		return fmt.Errorf("recovery expired with %d stop confirmations, last observation stopped: %t", stopped, lastStopped)
	}
	r.result.classification = "passed"
	return nil
}

func temporaryManagementError(err error) bool {
	return !errors.Is(err, limavm.ErrTrust) && (errors.Is(err, limavm.ErrTransient) || transientRebootError(err))
}

// Only read-only operations can be repeated after a lost SSH reply.
func (r *rehearsal) retrySSH(ctx context.Context, op, script string) (string, error) {
	for delay := time.Second; ctx.Err() == nil; delay = min(10*time.Second, 2*delay) {
		out, err := r.command(ctx, script, nil)
		if err == nil {
			return out, nil
		}
		if !r.record(op, map[string]any{"error": diagnostic(err)}) {
			return "", r.result.evidenceErr
		}
		if !temporaryManagementError(err) || !rebootPause(ctx, delay) {
			return "", err
		}
	}
	return "", ctx.Err()
}

func (r *rehearsal) confirmKernel(ctx context.Context) error {
	for delay := time.Second; ctx.Err() == nil; delay = min(10*time.Second, 2*delay) {
		out, err := r.command(ctx, "cat "+r.dir+"/marker /proc/sys/kernel/random/boot_id", nil)
		if err != nil {
			if !r.record("connection", map[string]any{"error": diagnostic(err)}) {
				return r.result.evidenceErr
			}
			if !temporaryManagementError(err) || !rebootPause(ctx, delay) {
				return err
			}
			continue
		}
		marker, kernel, _ := strings.Cut(out, "\n")
		valid := marker == r.marker && limavm.ValidID.MatchString(kernel)
		changed := valid && kernel != r.kernel
		if !r.record("confirmation", map[string]any{"marker_matches": marker == r.marker, "kernel_boot_id": boundedObservation(kernel), "confirmed": changed, "target": r.target}) {
			return r.result.evidenceErr
		}
		if !valid {
			r.untrusted = true
			return errors.New("persistent marker or kernel identity mismatch")
		}
		if changed {
			r.confirmed = true
			return nil
		}
		if !rebootPause(ctx, delay) {
			break
		}
	}
	return ctx.Err()
}

func (r *rehearsal) recoverAgent(ctx context.Context, d *delivery, before *client.AgentInfo, id string) (err error) {
	r.unit = "recovery-" + r.workload.RequestID + ".service"
	r.invocation, r.pid = "", 0
	r.socket += "-recovery"
	if !r.record("recovery", map[string]any{"unit": r.unit, "directory": r.dir}) {
		return r.result.evidenceErr
	}
	// Move stale evidence before launch. The new listener can have exactly
	// the same PID, address and timestamp as the one left by the old boot.
	script := "cd " + r.dir + "\nsha256sum -c --status - <<'SUMS'\n"
	for _, name := range []string{"remote-agent", "testprog", "agent.json", "agent.crt", "agent.key", "client-ca.crt"} {
		script += fmt.Sprintf("%s  %s\n", d.sums[name], name)
	}
	script += `SUMS
if test -e state/agent/listen.json; then mv state/agent/listen.json listen.previous; fi`
	if _, err := r.command(ctx, script, nil); err != nil {
		if !errors.Is(err, limavm.ErrTransient) {
			r.result.classification = "infrastructure_error"
		}
		return err
	}
	r.launched = true
	_, err = r.command(ctx, r.startService(), nil)
	if !r.record("launch", map[string]any{"unit": r.unit, "error": diagnostic(err)}) {
		return r.result.evidenceErr
	}
	if err != nil && !temporaryManagementError(err) {
		r.result.classification = "infrastructure_error"
		return err
	}
	out, err := r.retrySSH(ctx, "discovery", r.discoverService())
	if err != nil {
		return err
	}
	listen, err := r.bindService(ctx, out)
	if err != nil {
		return err
	}
	stop, err := r.recoveryForward(ctx, listen.Address)
	if err != nil {
		r.untrusted = errors.Is(err, limavm.ErrTrust)
		return err
	}
	defer func() {
		e := stop()
		r.untrusted = r.untrusted || errors.Is(e, limavm.ErrTrust)
		err = errors.Join(err, e)
	}()
	r.url = "https://" + listen.Address
	r.api, err = r.newClient()
	if err != nil {
		return err
	}
	after, ok := rebootRead(ctx, r.rebootRun, "recovered agent", true, r.api.Agent)
	if !ok {
		return errors.New("cannot observe recovery agent")
	}
	if !matchesGuestAgent(after, listen) {
		r.result.classification = "infrastructure_error"
		return errors.New("recovery agent mismatched")
	}
	if !r.compareBoot(before, after) {
		return r.result.evidenceErr
	}
	p, ok := r.lookup(ctx, id, true)
	if !ok {
		return errors.New("cannot observe original process")
	}
	_, err = r.retrySSH(ctx, "continuity", r.checkUnit())
	r.judge(p, id, err == nil)
	r.observedProcess = err == nil && p.ID == id && p.RequestID == r.workload.RequestID && p.State == client.StateFinished && p.FinishedAt != nil &&
		p.Outcome != "" && (p.Outcome != client.OutcomeExited || p.ExitCode != nil)
	if err != nil {
		return err
	}
	if r.result.classification != "passed" {
		return errors.New("reboot findings did not pass")
	}
	return r.result.evidenceErr
}

func (r *rehearsal) recoveryForward(ctx context.Context, address string) (func() error, error) {
	var retry int
	for delay := time.Second; ctx.Err() == nil; delay = min(10*time.Second, 2*delay) {
		stop, err := r.forward(ctx, address)
		if err == nil {
			return stop, nil
		}
		if !r.record("forward", map[string]any{"error": diagnostic(err)}) || !temporaryManagementError(err) || !rebootPause(ctx, delay) {
			return nil, err
		}
		// A failed forward can leave its Unix socket on disk.
		retry++
		r.socket = fmt.Sprintf("%s/api-%d", filepath.Dir(r.socket), retry)
	}
	return nil, ctx.Err()
}
