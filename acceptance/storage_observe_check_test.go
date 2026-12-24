//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/bhilton/remote-agent/acceptance/limavm"
)

// TestStorageRefusal requires positive evidence and preserves any execution
// even if other observations or the evidence journal are unavailable.
func TestStorageRefusal(t *testing.T) {
	covers(t, "OPS-4", "REL-3", "QA-1", "ADR 0047")
	for _, tc := range []struct{ observation, verdict string }{
		{"0 0 0 unchanged unexpected filesystem UUID at /srv/cache", ""},
		{"0 0 0 unchanged /srv/cache is read-only", "inconclusive"},
		{"0 0 0 unchanged", "inconclusive"},
		{"", "inconclusive"},
		{"1 0 0", "failed"},
		{"0 12 0", "failed"},
		{"0 0 1", "failed"},
		{"0 0 0 changed", "failed"},
	} {
		r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t)}}
		if tc.verdict == "failed" {
			r.file.Close()
		}
		err := r.checkRefusal("normal", "wrong", tc.observation)
		if tc.verdict != "failed" {
			r.file.Close()
		}
		if (err == nil) != (tc.verdict == "") || r.result.classification != tc.verdict {
			t.Errorf("%q: %q, %v", tc.observation, r.result.classification, err)
		}
	}
}

// TestStorageMissingStart never repeats a start whose reply was lost.
func TestStorageMissingStart(t *testing.T) {
	covers(t, "OPS-4", "QA-1", "ADR 0047")
	r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t)}, d: &delivery{}}
	defer r.file.Close()
	r.roots = map[string]string{"normal": "root"}
	attempts := 0
	r.ssh = func(_ context.Context, script string, _ io.Reader) (string, error) {
		switch {
		case strings.Contains(script, "systemctl start"):
			attempts++
			if attempts > 1 || !strings.Contains(script, "/etc/fstab") {
				t.Fatal("repeated or unguarded start")
			}
			return "", limavm.ErrTransient
		case strings.Contains(script, "ExecMainStartTimestampMonotonic"):
			return "0 0 0 unchanged not-found", nil
		default:
			return "ubuntu 24.04 aarch64 12345678-abcd-4abc-8def-001122334455 root", nil
		}
	}
	if err := r.observeFault(t.Context(), "normal", "missing"); err == nil || attempts != 1 {
		t.Fatalf("start attempts %d, error %v", attempts, err)
	}
}
