//go:build !acceptance_bundle

package acceptance

import (
	"encoding/json"
	"math"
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

// TestTransportMeasurements checks the actual hosted report so a missing
// workload cannot pass through the commands-only smoke test.
func TestTransportMeasurements(t *testing.T) {
	covers(t, "PERF-1", "FILE-1", "FILE-2", "ADR 0041", "ADR 0044")
	path := os.Getenv("PERF_REPORT")
	if path == "" {
		t.Skip("requires a full performance report")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		TLS     struct{ Profile, Version, CipherSuite string }
		Samples map[string][]float64
		Summary map[string]struct {
			Count                 int
			Min, Median, P95, Max float64
		}
		BatchCPU map[string]struct {
			MS, MSPerGiB, MSPerRequest float64
			BelowResolution            bool
		}
	}
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.TLS.Profile != "ECDSA P-256" || r.TLS.Version == "" || r.TLS.CipherSuite == "" {
		t.Fatalf("missing TLS profile or negotiation details: %+v", r.TLS)
	}
	check := func(key string, n int) []float64 {
		t.Helper()
		v := r.Samples[key]
		if len(v) != n {
			t.Fatalf("%s: got %d samples, want %d", key, len(v), n)
		}
		for i, x := range v {
			if x <= 0 {
				t.Fatalf("%s[%d] = %g", key, i, x)
			}
		}
		summary := r.Summary[key]
		if summary.Count != n || summary.Min <= 0 || summary.Min > summary.Median || summary.Median > summary.P95 || summary.P95 > summary.Max {
			t.Fatalf("%s: missing or invalid summary %+v", key, summary)
		}
		return v
	}
	cpu := func(key string, gib float64) {
		t.Helper()
		b, ok := r.BatchCPU[key]
		if !ok || b.MS < 0 || b.BelowResolution != (b.MS == 0) {
			t.Fatalf("%s: missing or invalid CPU batch %+v", key, b)
		}
		if gib == 0 {
			if b.MSPerRequest != b.MS/100 {
				t.Errorf("%s: invalid per-request CPU %+v", key, b)
			}
		} else if b.MSPerGiB != b.MS/gib {
			t.Errorf("%s: invalid per-GiB CPU %+v", key, b)
		}
	}
	for _, prefix := range []string{"", "tls_"} {
		for name, mib := range map[string]float64{"download_1024": 1024, "upload_1": 1, "upload_256": 256} {
			key := prefix + name
			elapsed := check(key+"_ms", 5)
			rate := check(key+"_MiB_per_s", 5)
			// The two unit conversions can round differently even for the same duration.
			for i, ms := range elapsed {
				if math.Abs(ms*rate[i]/(1000*mib)-1) > 1e-12 {
					t.Errorf("%s[%d]: %g ms disagrees with %g MiB/s", key, i, ms, rate[i])
				}
			}
			cpu(key, 5*mib/1024)
		}
	}
	handshake := check("tls_handshake_ms", 100)
	request := check("tls_fresh_request_ms", 100)
	check("tls_credentials_ms", 100)
	cpu("tls_fresh_request", 0)
	for i, h := range handshake {
		if h > request[i] {
			t.Errorf("handshake exceeds request at sample %d", i)
		}
	}
}
