//go:build !acceptance_bundle

package acceptance

import (
	"context"
	"flag"
	"testing"

	"github.com/bhilton/remote-agent/client"
)

var rescueSubstitute = flag.String("rescue-substitute", "", "exclusive substitute Lima disk assigned to both guests")

func init() {
	flag.Bool("storage-faults", false, "exercise mount failures on both disposable rescue guests")
}

// TestUbuntuStorageFailures checks service refusal and recovery on both roots.
func TestUbuntuStorageFailures(t *testing.T) {
	covers(t, "QA-1", "PLAT-4", "OPS-4", "OPS-5", "REL-3", "REL-4", "PROC-2", "SEC-5", "ADR 0047", "ADR 0048", "ADR 0053")
	runRescue(t, "storage-faults")
}

func (r *rescueRun) storageFailures(ctx context.Context) error {
	for _, mode := range []string{client.BootModeNormal, client.BootModeRecovery} {
		if err := r.visit(ctx, mode, func() error {
			if err := r.install(ctx, mode); err != nil {
				return err
			}
			return r.prepareFaults(ctx, mode)
		}); err != nil {
			return err
		}
		if err := r.exerciseFaults(ctx, mode); err != nil {
			return err
		}
	}
	return nil
}

func (r *rescueRun) exerciseFaults(ctx context.Context, mode string) error {
	faults := []string{"missing", "wrong", "ro"}
	var original rescueJob
	if err := r.visit(ctx, mode, func() error {
		if err := r.withAgent(ctx, mode, true, func(instance string) error {
			original = r.newJob(instance, mode+"-control")
			return r.runHelper(ctx, &original)
		}); err != nil {
			return err
		}
		return r.injectFault(ctx, mode, faults[0])
	}); err != nil {
		return err
	}

	for i, fault := range faults {
		// Only the fault boot replaces the healthy root check with fault evidence.
		if err := r.visitGuest(ctx, mode, func() error {
			if err := r.observeFault(ctx, mode, fault); err != nil {
				return err
			}
			return r.restoreFault(ctx, mode, fault)
		}); err != nil {
			return err
		}
		if err := r.visit(ctx, mode, func() error {
			if err := r.withAgent(ctx, mode, true, func(instance string) error {
				if err := r.lookupHelper(ctx, original); err != nil {
					return err
				}
				fresh := r.newJob(instance, mode+"-"+fault)
				return r.runHelper(ctx, &fresh)
			}); err != nil {
				return err
			}
			if i+1 < len(faults) {
				return r.injectFault(ctx, mode, faults[i+1])
			}
			if err := r.removeDecoys(ctx, mode); err != nil {
				return err
			}
			return r.cleanupService(ctx, mode)
		}); err != nil {
			return err
		}
	}
	return nil
}
