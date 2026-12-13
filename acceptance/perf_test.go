package acceptance

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestPerformanceExperiment checks the experiment's command measurements
// without imposing a timing threshold on a shared CI machine.
func TestPerformanceExperiment(t *testing.T) {
	covers(t, "PERF-1", "PROC-12", "ADR 0044")
	if os.Getenv("PERF_EXPERIMENT") != "1" {
		t.Skip("run with the performance experiment only")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "perf"+filepath.Ext(agentBinary))
	if err := build(program, modulePath+"/experiments/perf"); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(dir, "report.json")
	cmd := exec.CommandContext(t.Context(), program, "-commands-only", "-agent", agentBinary, "-helper", helperBinary, "-report", report)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Commands struct {
			First                    float64
			Direct, Startup, Outcome []float64
		}
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	c := result.Commands
	if c.First <= 0 || len(c.Direct) != 100 || len(c.Startup) != 100 || len(c.Outcome) != 100 {
		t.Fatalf("incomplete command samples: first %g, direct %d, startup %d, outcome %d", c.First, len(c.Direct), len(c.Startup), len(c.Outcome))
	}
	for i, d := range c.Direct {
		if d <= 0 || c.Outcome[i] <= 0 || c.Startup[i] < 0 {
			t.Errorf("invalid durations at sample %d", i)
		}
	}
}
