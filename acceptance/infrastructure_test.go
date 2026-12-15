package acceptance

import (
	"testing"
	"time"
)

// TestDelayedMarker exercises a real synchronization wait without depending
// on how long a guest takes to start a binary. The bundle check also runs
// this case with a helper timeout shorter than the deliberate delay.
func TestDelayedMarker(t *testing.T) {
	covers(t, "QA-1", "ADR 0022")
	t.Parallel()
	marker := newGate(t)

	// Charge scheduling delays to the wait so a late first poll cannot pass.
	start := time.Now()
	stop := marker.openAfter(250 * time.Millisecond)
	defer stop()
	awaitFileSince(t, marker.path, start)
}
