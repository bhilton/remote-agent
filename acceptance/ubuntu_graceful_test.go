//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const gracefulAction = "sudo -n systemctl reboot"

func (r *rehearsal) enableGraceful() {
	r.graceful = true
	r.measurement = "inconclusive"
	r.requestReboot = r.gracefulReboot
}

func (r *rehearsal) gracefulReboot(ctx context.Context) (bool, error) {
	// Only a refusal before dispatch rules out a queued reboot. After
	// dispatch even a nonzero exit can mean a lost D-Bus reply.
	reply, err := r.command(ctx, "if ! sudo -n -l systemctl reboot >/dev/null; then echo rejected; exit 0; fi\n"+gracefulAction+"\necho acknowledged", nil)
	if err != nil {
		return false, err
	}
	switch reply {
	case "acknowledged":
		return false, nil
	case "rejected":
		return true, errors.New("sudo preflight rejected systemctl reboot")
	default:
		return false, errors.New("unknown systemctl reply")
	}
}

// The default journal can include volatile entries which will not survive reboot.
func (r *rehearsal) journalQuery(fields string) string {
	return `sudo -n journalctl --directory="/var/log/journal/$(cat /etc/machine-id)" --no-pager -o json --output-fields=` + fields + " _BOOT_ID=" + strings.ReplaceAll(r.kernel, "-", "")
}

type journalEntry struct {
	Boot      string `json:"_BOOT_ID"`
	Timestamp string `json:"__MONOTONIC_TIMESTAMP"`
	PID       string `json:"_PID"`
	Unit      string `json:"UNIT"`
	Job       string `json:"JOB_TYPE"`
	Result    string `json:"JOB_RESULT"`
}

func (r *rehearsal) readEntry(ctx context.Context, query string) (journalEntry, error) {
	var entry journalEntry
	out, err := r.command(ctx, query+" -n 1", nil)
	if err != nil {
		return entry, err
	}
	if json.Unmarshal([]byte(out), &entry) != nil || entry.Boot != strings.ReplaceAll(r.kernel, "-", "") {
		return entry, errors.New("missing or invalid original boot journal entry")
	}
	return entry, nil
}

func (r *rehearsal) orderlyProbe(ctx context.Context, probe string, observation map[string]any) error {
	if _, err := r.readEntry(ctx, r.journalQuery("_BOOT_ID")); err != nil {
		return fmt.Errorf("persistent journal: %w", err)
	}
	out, err := r.command(ctx, probe+`
systemctl is-active --quiet multi-user.target
python3 -c 'import time; print(time.clock_gettime_ns(time.CLOCK_MONOTONIC) // 1000)'`, nil)
	if err != nil {
		return err
	}
	r.probeUS, err = strconv.ParseUint(out, 10, 64)
	if err != nil || r.probeUS == 0 {
		return errors.New("invalid guest monotonic clock sample")
	}
	observation["kernel_boot_id"] = r.kernel
	observation["monotonic_us"] = r.probeUS
	return nil
}

func (r *rehearsal) observeShutdown(ctx context.Context, unit string) error {
	query := r.journalQuery("_PID,UNIT,JOB_TYPE,JOB_RESULT") + " _PID=1 UNIT=multi-user.target JOB_TYPE=stop JOB_RESULT=done"
	entry, err := r.readEntry(ctx, query)
	stamp, parseErr := strconv.ParseUint(entry.Timestamp, 10, 64)
	if err == nil && (entry.PID != "1" || entry.Unit != "multi-user.target" || entry.Job != "stop" || entry.Result != "done" || parseErr != nil || stamp <= r.probeUS) {
		err = errors.New("no successful target stop after final probe")
	}
	if err == nil && r.observedProcess {
		r.measurement = "complete"
	}
	if !r.record("shutdown", map[string]any{"entry": entry, "error": diagnostic(err), "measurement": r.measurement}) {
		return r.result.evidenceErr
	}
	// Unit events aid diagnosis but their absence cannot disprove a target stop.
	if ctx.Err() == nil && !r.untrusted {
		// Keep the latest shutdown messages first within the SSH capture limit.
		events, e := r.command(ctx, r.journalQuery("UNIT,MESSAGE,JOB_TYPE,JOB_RESULT")+" -u "+unit+" --reverse -n 8", nil)
		r.record("unit_events", map[string]any{"unit": unit, "entries": events, "error": diagnostic(e)})
		if r.untrusted {
			return errors.Join(err, e)
		}
	}
	return errors.Join(err, r.result.evidenceErr)
}
