//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestStorageFixture requires the original file and the current assignment
// to be checked in the same operation that publishes the new fstab.
func TestStorageFixture(t *testing.T) {
	covers(t, "QA-1", "OPS-4", "ADR 0047")
	r := &rescueRun{rehearsal: &rehearsal{rebootRun: testJournal(t), kernel: "boot", marker: "token"}}
	defer r.file.Close()
	r.cacheUUID, r.spareUUID = "cache", "spare"
	r.roots = map[string]string{"normal": "root"}
	for _, fault := range []string{"missing", "wrong", "ro"} {
		for _, restore := range []bool{false, true} {
			from, to := "", fault
			if restore {
				from, to = to, from
			}
			calls := 0
			r.ssh = func(_ context.Context, s string, _ io.Reader) (string, error) {
				calls++
				before, _, ok := strings.Cut(s, "mv -T")
				if !ok {
					t.Fatal("missing atomic replacement")
				}
				for _, need := range []string{"boot", "token", "root", "/root/qualification-fstab", "cmp - /etc/fstab", "test ! -L", r.fstabLine(to)} {
					if !strings.Contains(before, need) {
						t.Fatalf("missing %s before replacement", need)
					}
				}
				if !strings.Contains(before, r.fstabLine(from)) {
					t.Fatal("missing expected source")
				}
				if !restore && !strings.Contains(before, "systemctl stop") {
					t.Fatal("live service")
				}
				return "", errors.New("ambiguous mutation")
			}
			var err error
			if restore {
				err = r.restoreFault(t.Context(), "normal", fault)
			} else {
				err = r.injectFault(t.Context(), "normal", fault)
			}
			if calls != 1 || err == nil {
				t.Fatalf("calls=%d, error %v", calls, err)
			}
		}
	}
}

// TestStorageTableDrift exercises the guest comparison with disposable files.
func TestStorageTableDrift(t *testing.T) {
	covers(t, "OPS-4", "QA-1", "ADR 0047")
	if _, err := exec.LookPath("sha256sum"); runtime.GOOS == "windows" || err != nil {
		t.Skip("requires Unix shell and sha256sum")
	}
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(dir+"/"+name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const baseline = "UUID=root / ext4 defaults 0 1\n"
	write("qualification-fstab", baseline)
	write("qualification-cache", "cache\n")
	write("qualification-substitute", "spare\n")
	r := &rescueRun{}
	r.cacheUUID, r.spareUUID, r.fstabSHA = "cache", "spare", fmt.Sprintf("%x", sha256.Sum256([]byte(baseline)))
	for fault, line := range map[string]string{
		"":        "UUID=cache /srv/cache ext4 defaults,nofail 0 2\n",
		"missing": "",
		"wrong":   "UUID=spare /srv/cache ext4 defaults,nofail 0 2\n",
		"ro":      "UUID=cache /srv/cache ext4 ro,nofail 0 2\n",
	} {
		// Only ownership needs a stub. Resolve all paths relative to the fixture.
		script := "stat() { echo 0; }\n" + strings.NewReplacer("/root/", "./", "/etc/", "./").Replace(r.fstabCheck(fault))
		for _, extra := range []string{"", "# drift\n"} {
			write("fstab", extra+baseline+line)
			cmd := exec.Command("sh", "-eu", "-c", script)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); (err == nil) != (extra == "") {
				t.Errorf("fault %q, extra %q: %v %s", fault, extra, err, out)
			}
		}
	}
}
