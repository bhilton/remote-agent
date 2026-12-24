//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"io"
	"strings"
	"testing"
)

// TestRescueStorage refuses a different root or cache even with a valid SSH pin.
func TestRescueStorage(t *testing.T) {
	covers(t, "PLAT-4", "OPS-4", "ADR 0047")
	const root = "10000000-0000-4000-8000-000000000000"
	const cache = "20000000-0000-4000-8000-000000000000"
	const first = "30000000-0000-4000-8000-000000000000"
	const second = "40000000-0000-4000-8000-000000000000"
	r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t), marker: "token"}}
	defer r.file.Close()
	observation := "ubuntu 24.04 aarch64 " + first + " " + root + " " + cache + " " + cache + " ext4 rw,relatime"
	r.ssh = func(context.Context, string, io.Reader) (string, error) { return observation, nil }
	if err := r.checkRoot(t.Context(), "normal"); err != nil {
		t.Fatal(err)
	}
	good := strings.Replace(observation, first, second, 1) + " token"
	for name, bad := range map[string]string{
		"root changed":   strings.Replace(good, root, first, 1),
		"cache changed":  strings.ReplaceAll(good, cache, first),
		"wrong mount":    strings.Replace(good, cache, first, 1),
		"wrong mode":     strings.Replace(good, "24.04", "26.04", 1),
		"old kernel":     strings.Replace(good, second, first, 1),
		"read only":      strings.Replace(good, "rw", "ro", 1),
		"wrong marker":   strings.Replace(good, "token", "other", 1),
		"missing marker": strings.TrimSuffix(good, " token"),
	} {
		observation = bad
		if err := r.checkRoot(t.Context(), "normal"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	observation = strings.Replace(good, "24.04", "26.04", 1)
	if err := r.checkRoot(t.Context(), "recovery"); err == nil {
		t.Fatal("normal root accepted for recovery")
	}
	observation = good
	if err := r.checkRoot(t.Context(), "normal"); err != nil {
		t.Fatal(err)
	}
}

// TestRescueExecutable requires the pinned bytes at the persistent path.
// A different binary can report the same development version.
func TestRescueExecutable(t *testing.T) {
	covers(t, "OPS-4", "REL-3", "ADR 0048")
	const base = "/srv/cache/ra-test"
	hash := strings.Repeat("a", 64)
	r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t), pid: 42}, base: base, d: &delivery{sums: map[string]string{"remote-agent": hash}}}
	defer r.file.Close()
	want := base + "/remote-agent\n" + hash + "  /proc/42/exe"
	for _, obs := range []string{strings.Replace(want, base, "/usr/bin", 1), strings.Replace(want, hash, strings.Repeat("0", 64), 1), want} {
		r.ssh = func(context.Context, string, io.Reader) (string, error) { return obs, nil }
		if err := r.verifyService(t.Context(), "normal"); (err == nil) != (obs == want) {
			t.Fatalf("observation %q, error %v", obs, err)
		}
	}
}

// TestRescueRepairIdentity prevents untrusted agent output from becoming
// part of a privileged script or authorizing a change without evidence.
func TestRescueRepairIdentity(t *testing.T) {
	covers(t, "PROC-2", "ADR 0047")
	r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t)}}
	defer r.file.Close()
	r.ssh = func(context.Context, string, io.Reader) (string, error) {
		t.Fatal("unexpected guest command")
		return "", nil
	}
	if _, _, err := r.damage(t.Context(), "../another"); err == nil {
		t.Fatal("accepted path traversal")
	}
	if err := r.repair(t.Context(), "original"); err == nil {
		t.Fatal("repair without a trusted copy")
	}
	r.savedSHA = strings.Repeat("a", 64)
	if err := r.repair(t.Context(), "../another"); err == nil {
		t.Fatal("accepted path traversal")
	}
}

// TestRescueCleanup requires evidence of assignment in the same SSH command
// that disables the service and removes its state.
func TestRescueCleanup(t *testing.T) {
	covers(t, "OPS-4", "ADR 0048")
	r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t), kernel: "boot", marker: "token"}}
	defer r.file.Close()
	r.cacheUUID = "cache"
	var cleaned bool
	r.ssh = func(_ context.Context, script string, _ io.Reader) (string, error) {
		before, after, ok := strings.Cut(script, "systemctl disable")
		if ok {
			if !strings.Contains(before, r.cacheGuard()) || !strings.Contains(after, `rm -r "$d"`) {
				t.Fatal("cleanup must verify the mount, boot and marker before disabling and removing")
			}
			cleaned = true
		}
		return "", nil
	}
	if err := r.cleanupService(t.Context(), "normal"); err != nil || !cleaned {
		t.Fatalf("cleaned=%t error=%v", cleaned, err)
	}
}
