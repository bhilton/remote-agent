package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// writeConfig writes content as a configuration file in a new directory and
// returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDeveloperDefaultsWithoutFile(t *testing.T) {
	cfg, unknown, err := Load(Options{Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		DeveloperMode: true,
		Listen:        "127.0.0.1:8443",
		StateDir:      filepath.Join(os.TempDir(), "remote-agent-dev"),
		Log:           Log{Level: slog.LevelInfo, MaxFileMB: 10, MaxFiles: 10},
		ProcessMaxAge: 30 * 24 * time.Hour,
		Connections:   Connections{IdleTimeout: 120 * time.Second, StallTimeout: 60 * time.Second, MaxOpen: 256},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
	if len(unknown) != 0 {
		t.Errorf("unknown settings %v, want none", unknown)
	}
}

func TestLoadReadsEverySetting(t *testing.T) {
	path := writeConfig(t, `{
		"listen": "[::1]:0",
		"state_dir": "state",
		"log": {"level": "debug", "max_file_mb": 3, "max_files": 4},
		"boot_mode": "recovery",
		"processes": {"max_age_seconds": 90},
		"connections": {"idle_timeout_seconds": 86400, "stall_timeout_seconds": 1, "max_open": 65536},
		"developer": {"allow_non_loopback": true, "boot_id": "simulated-2"}
	}`)
	cfg, _, err := Load(Options{Path: path, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		DeveloperMode: true,
		Listen:        "[::1]:0",
		StateDir:      filepath.Join(filepath.Dir(path), "state"),
		Log:           Log{Level: slog.LevelDebug, MaxFileMB: 3, MaxFiles: 4},
		BootMode:      "recovery",
		ProcessMaxAge: 90 * time.Second,
		Connections:   Connections{IdleTimeout: 24 * time.Hour, StallTimeout: time.Second, MaxOpen: 65536},
		Developer:     Developer{AllowNonLoopback: true, BootID: "simulated-2"},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
}

// A relative path is resolved against the directory of the file, not the
// working directory, because the same volume is mounted at a different path
// in each environment (ADR 0019).
func TestLoadResolvesRelativeStateDirAgainstFile(t *testing.T) {
	path := writeConfig(t, `{"state_dir": "../var/state"}`)
	t.Chdir(t.TempDir())
	cfg, _, err := Load(Options{Path: path, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Dir(filepath.Dir(path)), "var", "state")
	if cfg.StateDir != want {
		t.Errorf("state_dir = %q, want %q", cfg.StateDir, want)
	}
}

func TestLoadKeepsAbsoluteStateDir(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, `{"state_dir": `+quote(dir)+`}`)
	cfg, _, err := Load(Options{Path: path, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDir != dir {
		t.Errorf("state_dir = %q, want %q", cfg.StateDir, dir)
	}
}

func TestLoadReportsUnknownSettings(t *testing.T) {
	path := writeConfig(t, `{
		"tls": {"cert": "agent.pem"},
		"Listen": "127.0.0.1:1",
		"log": {"colour": true},
		"processes": {"limit": 5},
		"connections": {"max_connections": 5},
		"developer": {"clock": "x"}
	}`)
	cfg, unknown, err := Load(Options{Path: path, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Listen", "connections.max_connections", "developer.clock", "log.colour", "processes.limit", "tls"}
	if !reflect.DeepEqual(unknown, want) {
		t.Errorf("unknown = %v, want %v", unknown, want)
	}
	// Names are matched exactly: "Listen" is not "listen".
	if cfg.Listen != "127.0.0.1:8443" {
		t.Errorf("listen = %q, want the default", cfg.Listen)
	}
}

func TestLoadAcceptsByteOrderMark(t *testing.T) {
	path := writeConfig(t, "\xEF\xBB\xBF"+`{"listen": "127.0.0.1:0"}`)
	if _, _, err := Load(Options{Path: path, Dev: true}); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsInvalidFiles(t *testing.T) {
	cases := map[string]struct {
		content string
		want    string
	}{
		"empty file":          {``, "must hold one JSON object"},
		"not json":            {`listen = "x"`, "must hold one JSON object"},
		"array":               {`[]`, "must hold one JSON object"},
		"null":                {`null`, "must hold one JSON object"},
		"trailing data":       {`{} {}`, "must hold one JSON object"},
		"invalid utf-8":       {"{\"state_dir\": \"\xff\"}", "not valid UTF-8"},
		"listen type":         {`{"listen": 8443}`, "listen: must be a string"},
		"listen null":         {`{"listen": null}`, "listen: must be a string, not null"},
		"listen no port":      {`{"listen": "127.0.0.1"}`, "listen: "},
		"listen port range":   {`{"listen": "127.0.0.1:65536"}`, "listen: port"},
		"listen port sign":    {`{"listen": "127.0.0.1:+80"}`, "listen: port"},
		"listen host name":    {`{"listen": "localhost:8443"}`, "host names are not accepted"},
		"state_dir empty":     {`{"state_dir": ""}`, "state_dir: must not be empty"},
		"state_dir type":      {`{"state_dir": ["a"]}`, "state_dir: must be a string"},
		"log type":            {`{"log": "debug"}`, "log: must be an object"},
		"log level":           {`{"log": {"level": "loud"}}`, "log.level: "},
		"log level type":      {`{"log": {"level": 1}}`, "log.level: must be a string"},
		"log size zero":       {`{"log": {"max_file_mb": 0}}`, "log.max_file_mb: "},
		"log size fraction":   {`{"log": {"max_file_mb": 1.5}}`, "log.max_file_mb: must be a whole number"},
		"log files negative":  {`{"log": {"max_files": -1}}`, "log.max_files: "},
		"log files string":    {`{"log": {"max_files": "10"}}`, "log.max_files: must be a whole number"},
		"developer type":      {`{"developer": true}`, "developer: must be an object"},
		"allow_non_loopback":  {`{"developer": {"allow_non_loopback": "yes"}}`, "developer.allow_non_loopback: must be true or false"},
		"non-loopback listen": {`{"listen": "0.0.0.0:0"}`, "not a loopback address"},
		"boot mode":           {`{"boot_mode": "rescue"}`, "boot_mode: "},
		"boot mode type":      {`{"boot_mode": 1}`, "boot_mode: must be a string"},
		"processes type":      {`{"processes": 30}`, "processes: must be an object"},
		"age below zero":      {`{"processes": {"max_age_seconds": -1}}`, "processes.max_age_seconds: "},
		"age with a fraction": {`{"processes": {"max_age_seconds": 0.5}}`, "processes.max_age_seconds: must be a whole number"},
		"age past the limit":  {`{"processes": {"max_age_seconds": 9223372036854775807}}`, "processes.max_age_seconds: "},
		"connections type":    {`{"connections": 60}`, "connections: must be an object"},
		"idle zero":           {`{"connections": {"idle_timeout_seconds": 0}}`, "connections.idle_timeout_seconds: must be from 1 to 86400"},
		"idle past a day":     {`{"connections": {"idle_timeout_seconds": 86401}}`, "connections.idle_timeout_seconds: must be from 1 to 86400"},
		"idle fraction":       {`{"connections": {"idle_timeout_seconds": 1.5}}`, "connections.idle_timeout_seconds: must be a whole number"},
		"idle string":         {`{"connections": {"idle_timeout_seconds": "120"}}`, "connections.idle_timeout_seconds: must be a whole number"},
		"idle null":           {`{"connections": {"idle_timeout_seconds": null}}`, "connections.idle_timeout_seconds: must be a whole number, not null"},
		"stall zero":          {`{"connections": {"stall_timeout_seconds": 0}}`, "connections.stall_timeout_seconds: must be from 1 to 86400"},
		"stall negative":      {`{"connections": {"stall_timeout_seconds": -5}}`, "connections.stall_timeout_seconds: must be from 1 to 86400"},
		"stall past a day":    {`{"connections": {"stall_timeout_seconds": 86401}}`, "connections.stall_timeout_seconds: must be from 1 to 86400"},
		"stall fraction":      {`{"connections": {"stall_timeout_seconds": 0.5}}`, "connections.stall_timeout_seconds: must be a whole number"},
		"max open zero":       {`{"connections": {"max_open": 0}}`, "connections.max_open: must be from 1 to 65536"},
		"max open past limit": {`{"connections": {"max_open": 65537}}`, "connections.max_open: must be from 1 to 65536"},
		"max open string":     {`{"connections": {"max_open": "256"}}`, "connections.max_open: must be a whole number"},
		"max open fraction":   {`{"connections": {"max_open": 2.5}}`, "connections.max_open: must be a whole number"},
		"boot identity empty": {`{"developer": {"boot_id": ""}}`, "developer.boot_id: must not be empty"},
		"boot identity type":  {`{"developer": {"boot_id": 7}}`, "developer.boot_id: must be a string"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := Load(Options{Path: writeConfig(t, tc.content), Dev: true})
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, _, err := Load(Options{Path: filepath.Join(t.TempDir(), "absent.json"), Dev: true})
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error = %v, want a not-exist error", err)
	}
}

// SEC-3: developer mode serves without authentication, so it listens on the
// loopback address unless a second, explicit setting allows otherwise.
func TestDeveloperModeLoopbackRule(t *testing.T) {
	cases := map[string]struct {
		listen  string
		allow   bool
		refused bool
	}{
		"ipv4 loopback":             {"127.0.0.1:0", false, false},
		"other ipv4 loopback":       {"127.8.9.10:0", false, false},
		"ipv6 loopback":             {"[::1]:0", false, false},
		"ipv4-mapped loopback":      {"[::ffff:127.0.0.1]:0", false, false},
		"all interfaces":            {":0", false, true},
		"unspecified ipv4":          {"0.0.0.0:0", false, true},
		"unspecified ipv6":          {"[::]:0", false, true},
		"routable address":          {"192.0.2.1:0", false, true},
		"all interfaces, allowed":   {":0", true, false},
		"routable address, allowed": {"192.0.2.1:0", true, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := listenAddress(&tc.listen, true, tc.allow)
			if (err != nil) != tc.refused {
				t.Errorf("error = %v, want refused = %v", err, tc.refused)
			}
		})
	}
}

// SEC-8: outside developer mode the agent never starts without mutual TLS,
// which does not exist yet.
func TestLoadRefusesWithoutDeveloperMode(t *testing.T) {
	path := writeConfig(t, `{"listen": "127.0.0.1:0", "state_dir": "state"}`)
	_, _, err := Load(Options{Path: path})
	if !errors.Is(err, ErrMutualTLSUnavailable) {
		t.Errorf("error = %v, want ErrMutualTLSUnavailable", err)
	}
}

func TestLoadRefusesDeveloperSettingsWithoutDeveloperMode(t *testing.T) {
	path := writeConfig(t, `{"state_dir": "state", "developer": {}}`)
	_, _, err := Load(Options{Path: path})
	if err == nil || !strings.Contains(err.Error(), `"developer" settings are only allowed with --dev`) {
		t.Errorf("error = %v, want the developer settings error", err)
	}
}

func TestLoadRequiresConfigWithoutDeveloperMode(t *testing.T) {
	_, _, err := Load(Options{})
	if err == nil || !strings.Contains(err.Error(), "--config is required") {
		t.Errorf("error = %v, want the --config error", err)
	}
}

// quote returns s as a JSON string. Windows paths contain backslashes.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
