//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

func checkNonReturnJournal(t *testing.T, r *rehearsal, observations int) {
	t.Helper()
	if _, err := r.file.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("journal left open", err)
	}
	events, last, count := readRebootJournal(t, r.file.Name(), "lima_status")
	if last != "result" || count != observations ||
		events["case"]["case"] != "guest non-return" ||
		events["command"]["reply"] != "uncertain" ||
		events["command"]["stdout"] != "observed\n" ||
		events["cleanup"]["directory_removed"] != false ||
		events["cleanup"]["credentials_removed"] != false ||
		events["findings"]["rel_2"] != "inconclusive" ||
		events["result"]["classification"] != "passed" ||
		events["result"]["process"] != "unverified" {
		t.Fatalf("last event %q, observations %d, events %v", last, count, events)
	}
}

// TestNonReturnWindow checks that only a full observation window can pass.
func TestNonReturnWindow(t *testing.T) {
	covers(t, "QA-1", "PLAT-1", "ADR 0022")
	for _, tc := range []struct{ name, sequence, want string }{
		{"resolved", "Stopped Broken transient Stopped", "passed"},
		{"transition", "Running Stopping Stopped", "passed"},
		{"one", "Stopping Stopping Stopping Stopping Stopping Stopped", "inconclusive"},
		{"gap", "Stopped Stopped Broken", "inconclusive"},
		{"lost", "Stopped Stopped transient", "inconclusive"},
		{"stall", "Stopped Stopped stall", "inconclusive"},
		{"return", "Stopped Running Stopped", "inconclusive"},
		{"starting", "Stopped Starting Stopped", "inconclusive"},
		{"reassigned", "Stopped Stopped trust Stopped", "infrastructure_error"},
		{"short", "Stopped", "inconclusive"},
		{"cancel", "Stopped", "inconclusive"},
		{"journal", "Stopped Stopped journal", "infrastructure_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &rehearsal{rebootRun: testJournal(t), nonReturn: true}
				r.recovery = 30 * time.Second
				r.request = r.recovery
				seq := strings.Fields(tc.sequence)
				parentLimit := time.Minute
				if tc.name == "short" {
					parentLimit = 5 * time.Second
				}
				ctx, cancel := context.WithTimeout(t.Context(), parentLimit)
				defer cancel()
				if tc.name == "cancel" {
					time.AfterFunc(5*time.Second, cancel)
				}
				actions, calls := 0, 0
				var end time.Time
				r.requestReboot = func(ctx context.Context) (bool, error) {
					actions++
					end, _ = ctx.Deadline()
					time.Sleep(100 * time.Millisecond)
					return false, io.EOF
				}
				r.status = func(ctx context.Context) (string, error) {
					if d, _ := ctx.Deadline(); !d.Equal(end) {
						t.Fatal("reset deadline")
					}
					status := seq[min(calls, len(seq)-1)]
					calls++
					switch status {
					case "trust":
						return "", limavm.ErrTrust
					case "transient":
						return "", limavm.ErrTransient
					case "stall":
						<-ctx.Done()
						return "Stopped", nil
					case "journal":
						r.file.Close()
						return "Stopped", nil
					}
					return status, nil
				}
				err := r.finishGuest(r.restart(ctx, time.Now().Add(time.Hour), nil, nil, "id"))
				if actions != 1 || calls < 2 || r.result.classification != tc.want || (err == nil) != (tc.want == "passed") {
					t.Fatalf("actions=%d calls=%d result=%+v err=%v", actions, calls, r.result, err)
				}
				elapsed := time.Since(r.start)
				switch tc.name {
				case "short", "cancel":
					if elapsed != 5*time.Second {
						t.Fatal(elapsed)
					}
				case "reassigned", "journal":
					if calls != 3 {
						t.Fatal(calls)
					}
				case "return", "starting":
					if calls != 2 {
						t.Fatal(calls)
					}
				default:
					if elapsed != r.recovery || (tc.name != "stall" && calls != 6) {
						t.Fatal(elapsed, calls)
					}
				}
			})
		})
	}
}
