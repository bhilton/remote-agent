//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bhilton/remote-agent/acceptance/limavm"
	"github.com/bhilton/remote-agent/client"
)

var (
	rescueNormal   = flag.String("rescue-normal", "", "stopped disposable normal guest for recovery qualification")
	rescueInstance = flag.String("rescue-instance", "", "stopped disposable recovery guest")
	rescueCache    = flag.String("rescue-cache", "", "exclusive persistent Lima disk assigned to both guests")
)

type rescueRun struct {
	*rehearsal
	rescueStorage
	base          string
	verifier      []byte
	d             *delivery
	instances     map[string]bool
	guests        map[string]*limavm.Guest
	disk, private string
	substitute    string
}

// TestUbuntuRescue qualifies independent state with a cache disk handed
// between two explicitly assigned guests. Both must already be provisioned.
func TestUbuntuRescue(t *testing.T) {
	covers(t, "QA-1", "PLAT-4", "OPS-4", "OPS-5", "REL-3", "REL-4", "PROC-2", "SEC-5", "ADR 0047", "ADR 0048", "ADR 0053")
	runRescue(t, "rescue-instance")
}

func runRescue(t *testing.T, action string) {
	t.Helper()
	if enabled, err := guestOptIn(flag.CommandLine, action); err != nil {
		t.Fatal(err)
	} else if !enabled {
		t.Skip("no assigned recovery guests")
	}
	limit := 5 * time.Minute
	names := []string{*rescueNormal, *rescueInstance, *rescueCache}
	if action == "storage-faults" {
		names = append(names, *rescueSubstitute)
		limit = 15 * time.Minute
	}
	for _, name := range names {
		if err := validateRehearsal(name, *rebootBundle, *rebootEvidence); err != nil {
			t.Fatal(err)
		}
	}
	if *rescueNormal == *rescueInstance {
		t.Fatal("assign distinct normal and recovery guests")
	}
	ctx, cancel := context.WithTimeout(caseContext(t), recoveryLimit.or(limit))
	defer cancel()
	s := provision(t)
	d, err := prepareDelivery(ctx, *rebootBundle, s)
	if err != nil {
		t.Fatal(err)
	}
	r := &rescueRun{
		rehearsal: newRehearsal(t, s, *rescueNormal), d: d, disk: *rescueCache, substitute: *rescueSubstitute,
		guests: map[string]*limavm.Guest{
			client.BootModeNormal:   {Name: *rescueNormal},
			client.BootModeRecovery: {Name: *rescueInstance},
		},
	}
	r.realGuest = true
	r.marker = rand.Text()
	r.base = "/srv/cache/ra-" + r.workload.RequestID
	r.unit = "rescue-" + r.workload.RequestID + ".service"
	r.bootUnit, err = shippedBootUnit(*rebootBundle)
	if err != nil {
		t.Fatal(err)
	}
	r.verifier, err = os.ReadFile(filepath.Join(contractRoot, "deploy", "systemd", "verify-storage"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.verifier) == 0 {
		t.Fatal("empty storage verifier")
	}
	// Use a short path for the private Unix sockets on macOS.
	r.private, err = os.MkdirTemp("/tmp", "rescue-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.RemoveAll(r.private); err != nil {
			t.Error(err)
		}
	}()
	r.file, err = os.OpenFile(*rebootEvidence, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = r.pinGuests(ctx)
	if err == nil {
		if action == "storage-faults" {
			err = r.storageFailures(ctx)
		} else {
			err = r.lifecycle(ctx)
		}
	}
	err = errors.Join(err, ctx.Err())
	if err = r.finishRescue(err); err != nil {
		t.Fatalf("%s: %v", *rebootEvidence, err)
	}
}

func (r *rescueRun) pinGuests(ctx context.Context) error {
	details := map[string]any{
		"case": "independent recovery", "simulated": false, "revision": r.d.revision,
		"sha256": r.d.sums, "agent_sha256": r.fingerprint, "directory": r.base,
		"marker": r.marker, "unit": r.unit, "disk": r.disk,
	}
	if r.substitute != "" {
		details["case"] = "storage faults"
		details["substitute"] = r.substitute
	}
	if !r.record("case", details) {
		return r.result.evidenceErr
	}
	var firstKey string
	for mode, vm := range r.guests {
		g, err := vm.Stopped(ctx)
		if err != nil {
			return err
		}
		dir := filepath.Join(r.private, mode)
		if err = os.Mkdir(dir, 0700); err != nil {
			return err
		}
		key, err := vm.Pin(g, dir)
		if err != nil {
			return err
		}
		if key == firstKey {
			return errors.New("recovery guests share an SSH host key")
		}
		firstKey = key
		if !r.record("assignment", map[string]any{"mode": mode, "guest": vm.Name, "key": key}) {
			return r.result.evidenceErr
		}
	}
	return nil
}

func (r *rescueRun) visit(ctx context.Context, mode string, body func() error) error {
	return r.visitGuest(ctx, mode, func() error {
		if err := r.checkRoot(ctx, mode); err != nil {
			return err
		}
		return body()
	})
}

func (r *rescueRun) visitGuest(ctx context.Context, mode string, body func() error) error {
	vm := r.guests[mode]
	r.target = vm.Name
	r.dir = r.base + "/" + mode
	r.ssh = func(ctx context.Context, script string, input io.Reader) (string, error) {
		g, err := vm.Inspect(ctx)
		if err != nil {
			return "", err
		}
		return vm.SSH(ctx, g, script, input)
	}
	r.forward = func(ctx context.Context, address string) (func() error, error) {
		// Reaping SSH can leave its old socket path in place.
		r.socket = filepath.Join(r.private, rand.Text())
		return vm.Forward(ctx, r.socket, address, r.request)
	}
	return r.handoff(ctx, r.checkHandoff, limaAction, body)
}

// A timeout can leave both a running guest and a disk reservation. Never
// retry a start or stop, unlock a disk, or continue after a failed check.
func (r *rescueRun) handoff(ctx context.Context, check func(context.Context, string) error, act func(context.Context, string, string) error, body func() error) error {
	if err := check(ctx, ""); err != nil {
		return err
	}
	for _, action := range []string{"start", "stop"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !r.record("intent", map[string]any{"action": action, "guest": r.target}) {
			return r.result.evidenceErr
		}
		err := act(ctx, action, r.target)
		if err != nil {
			r.result.classification = "inconclusive"
		}
		if !r.record("action", map[string]any{"action": action, "guest": r.target, "error": diagnostic(err)}) || err != nil {
			return errors.Join(err, r.result.evidenceErr)
		}
		if action == "start" {
			if err = check(ctx, r.target); err != nil {
				return err
			}
			if err = body(); err != nil {
				return err
			}
			// Recheck ownership before issuing the stop, too.
			if err = check(ctx, r.target); err != nil {
				return err
			}
		}
	}
	return check(ctx, "")
}

func limaAction(ctx context.Context, action, name string) error {
	cmd, _, diag := limavm.Command(ctx, "limactl", action, "--tty=false", name)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("limactl %s %s: %w: %s", action, name, err, diag)
	}
	return ctx.Err()
}

func (r *rescueRun) checkHandoff(ctx context.Context, active string) error {
	var dir string
	for _, vm := range r.guests {
		var g limavm.Instance
		var err error
		if vm.Name == active {
			g, err = vm.Inspect(ctx)
			dir = g.Dir
		} else {
			g, err = vm.Stopped(ctx)
		}
		if err != nil {
			return err
		}
		if err = checkRescueDisk(g, r.disks()...); err != nil {
			return err
		}
	}
	cmd, out, diag := limavm.Command(ctx, "limactl", "disk", "list", "--json")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("disk inventory: %w: %s", err, diag)
	}
	if err := r.checkDiskOwners(out.String(), active, dir); err != nil {
		return err
	}
	handoff := map[string]any{"disk": r.disk, "active_guest": active}
	if r.substitute != "" {
		handoff["substitute"] = r.substitute
	}
	if !r.record("handoff", handoff) {
		return r.result.evidenceErr
	}
	return ctx.Err()
}

func (r *rescueRun) disks() []string {
	if r.substitute != "" {
		return []string{r.disk, r.substitute}
	}
	return []string{r.disk}
}

func checkRescueDisk(g limavm.Instance, expected ...string) error {
	pending := make(map[string]bool)
	for _, disk := range expected {
		pending[disk] = true
	}
	for _, disk := range g.AdditionalDisks {
		if !pending[disk.Name] || disk.Format == nil || *disk.Format {
			return fmt.Errorf("unexpected disk or format setting for %s on %s", disk.Name, g.Name)
		}
		delete(pending, disk.Name)
	}
	if len(pending) != 0 {
		return fmt.Errorf("expected disks %v on %s", expected, g.Name)
	}
	return nil
}

func (r *rescueRun) checkDiskOwners(inventory, active, dir string) error {
	for _, disk := range r.disks() {
		if err := checkCacheOwner(inventory, disk, active, dir); err != nil {
			return err
		}
	}
	return nil
}

func checkCacheOwner(inventory, disk, active, dir string) error {
	found := false
	for line := range strings.Lines(inventory) {
		// Missing owner fields do not prove release.
		var entry struct {
			Name                  string
			Instance, InstanceDir *string
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return err
		}
		if entry.Name == disk {
			if found || entry.Instance == nil || entry.InstanceDir == nil || *entry.Instance != active || *entry.InstanceDir != dir {
				return fmt.Errorf("unexpected reservation of disk %s", disk)
			}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("missing disk %s", disk)
	}
	return nil
}

// A lost reply leaves execution uncertain. Once an authenticated violation
// is observed, teardown or journal errors cannot erase that finding.
func (r *rescueRun) finishRescue(err error) error {
	result := &r.result
	_, certErr := errors.AsType[*tls.CertificateVerificationError](err)
	switch {
	case result.classification == "failed":
		if err == nil {
			err = errors.New("recovery contract violated")
		}
	case err == nil && result.evidenceErr == nil:
		result.classification = "passed"
	case result.evidenceErr != nil || certErr || errors.Is(err, limavm.ErrTrust) || isCertificateError(err):
		result.classification = "infrastructure_error"
	case result.classification == "inconclusive" || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, limavm.ErrTransient):
		result.classification = "inconclusive"
	default:
		result.classification = "infrastructure_error"
	}
	r.record("result", map[string]any{"classification": result.classification, "error": diagnostic(err)})
	result.evidenceErr = errors.Join(result.evidenceErr, r.file.Close())
	if result.evidenceErr != nil && result.classification != "failed" {
		result.classification = "infrastructure_error"
	}
	return errors.Join(err, result.evidenceErr)
}
