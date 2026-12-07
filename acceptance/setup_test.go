package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// agentSetup is what a case can change about the agent it starts.
type agentSetup struct {
	configDir string
	settings  map[string]any
}

// setupOption changes one thing about an agent before it starts.
type setupOption func(*agentSetup)

// withSetting sets one top-level setting in the configuration file, replacing
// the helper's default for it.
func withSetting(name string, value any) setupOption {
	return func(s *agentSetup) { s.settings[name] = value }
}

// inConfigDir puts the configuration file in dir instead of a new temporary
// directory. A second agent started with the same directory shares the first
// one's state location.
func inConfigDir(dir string) setupOption {
	return func(s *agentSetup) { s.configDir = dir }
}

// writeConfig writes the configuration file for one agent and returns its
// path and the absolute state location it names.
//
// The state location is given as a relative path, as a deployment would give
// it, so every case also exercises resolving against the file's directory.
func writeConfig(t *testing.T, opts ...setupOption) (configPath, stateDir string) {
	t.Helper()
	setup := &agentSetup{settings: map[string]any{
		"listen":    "127.0.0.1:0",
		"state_dir": "state",
	}}
	for _, opt := range opts {
		opt(setup)
	}
	if setup.configDir == "" {
		setup.configDir = t.TempDir()
	}
	content, err := json.MarshalIndent(setup.settings, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	configPath = filepath.Join(setup.configDir, "agent.json")
	if err := os.WriteFile(configPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir, _ = setup.settings["state_dir"].(string)
	if !filepath.IsAbs(stateDir) {
		stateDir = filepath.Join(setup.configDir, stateDir)
	}
	return configPath, stateDir
}
