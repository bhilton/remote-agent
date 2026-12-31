//go:build unix

package follow

import (
	"strings"
	"syscall"
	"testing"
)

func TestOnceAtCapacityReportsDeniedReplacement(t *testing.T) {
	d := fullLogs(t)
	f := d.follower(d.cursorAfter("*.log"), "*.log")
	d.rotate("000.log", "new")
	restore := d.blockResume("000.log")
	defer restore()
	var cause string
	got := collectAtCapacity(t, f, func(e Event) {
		if e.Kind == Problem && e.Path == d.path("000.log") {
			cause = e.Message
		}
	})
	if len(got.failures) != 1 || !strings.Contains(cause, syscall.EACCES.Error()) {
		t.Fatalf("expected permission error on 000.log, got errors for %v, cause %q", got.failures, cause)
	}
}
