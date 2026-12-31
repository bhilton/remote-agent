//go:build unix

package follow

import (
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOnceAtCapacityReportsDeniedReplacement(t *testing.T) {
	d := fullLogs(t)
	f := d.resumeLogs()
	d.rotate("000.log", "new")
	restore := d.blockResume("000.log")
	defer restore()
	var cause string
	got := collectAtCapacity(t, f, func(e Event) {
		if e.Kind == Problem && e.Path == d.path("000.log") {
			cause = e.Message
		}
	})
	if len(got.failures) != 1 || len(got.warnings) != 0 || !strings.Contains(cause, unix.EACCES.Error()) {
		t.Fatalf("expected permission error on 000.log, got errors for %v, cause %q", got.failures, cause)
	}
}
