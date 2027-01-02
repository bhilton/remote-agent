//go:build !acceptance_bundle

package acceptance

import (
	"os"
	"testing"
)

// TestFrameworkProbe exercises the installed client against a real TLS agent.
func TestFrameworkProbe(t *testing.T) {
	covers(t, "PROC-2", "PROC-3", "PROC-5", "PROC-6", "PROC-11", "LOG-2", "FILE-1", "QA-1", "ADR 0057")
	python, _ := installPythonClient(t)
	s := provision(t)
	a := startWithCredentials(t, s.config(t), s.settings()...)
	out := runPythonCommand(t, "../examples/workload", python, "-E", "-s", "probe.py", a.BaseURL, s.dir, os.Getenv("WORKLOAD_BINARY"), t.TempDir(), os.Getenv("WORKLOAD_SAMPLE"))
	t.Log(string(out))
}
