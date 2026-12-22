package acceptance

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const servicePath = "deploy/systemd/remote-agent.service"

// The lifecycle case overrides ExecStart and does not enable the service.
// Check the installation contract independently of those test overrides.
func TestShippedSystemdUnit(t *testing.T) {
	covers(t, "OPS-1", "REL-3", "ADR 0040", "ADR 0048")
	if runtime.GOOS != "linux" && contractRoot != ".." {
		t.Skip("only Linux bundles carry the service")
	}
	data, err := os.ReadFile(filepath.Join(contractRoot, servicePath))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Service.ExecStart":  "/usr/local/bin/remote-agent serve --config /etc/remote-agent/agent.json",
		"Unit.After":         "network.target",
		"Install.WantedBy":   "multi-user.target",
		"Service.Delegate":   "yes",
		"Service.KillMode":   "process",
		"Service.Restart":    "on-failure",
		"Service.RestartSec": "5s",
	}
	var section string
	got := map[string][]string{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[]")
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			name := section + "." + strings.TrimSpace(key)
			got[name] = append(got[name], strings.TrimSpace(value))
		}
	}
	for name, value := range want {
		if !slices.Equal(got[name], []string{value}) {
			t.Errorf("%s = %q, want only %q", name, got[name], value)
		}
	}
}
