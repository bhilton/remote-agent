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
	res := r.finish()
	if res.classification == "passed" {
		return nil
	}
	return errors.Join(fmt.Errorf("%s (identity %s, process %s, reason %s)", res.classification, res.identity, res.process, res.reason), err, res.evidenceErr)
}

// Only failure to start rules out disruption. Wait independently so an
// unresponsive host command cannot consume the time for observing SSH.
func (r *rehearsal) forceRestart(ctx context.Context) (bool, error) {
	cmd, out, diag := limavm.Command(ctx, "limactl", "restart", "--force", r.target)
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
	ctx, cancel := context.WithTimeout(parent, r.recovery)
	defer cancel()
	action := "restart --force"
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
		return fmt.Errorf("restart rejected: %v", err)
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
