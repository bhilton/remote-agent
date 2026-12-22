package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
		ProcessContainment: developerContainment(),
		DeveloperMode:      true,
		Listen:             "127.0.0.1:8443",
		StateDir:           filepath.Join(os.TempDir(), "remote-agent-dev"),
		Log:                Log{Level: slog.LevelInfo},
		ProcessMaxAge:      30 * 24 * time.Hour,
		IdleTimeout:        120 * time.Second,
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
		"log": {"level": "debug"},
		"boot_mode": "recovery",
		"processes": {"max_age_seconds": 90},
		"connections": {"idle_timeout_seconds": 86400},
		"developer": {"allow_non_loopback": true, "boot_id": "simulated-2"}
	}`)
	cfg, _, err := Load(Options{Path: path, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		ProcessContainment: developerContainment(),
		DeveloperMode:      true,
		Listen:             "[::1]:0",
		StateDir:           filepath.Join(filepath.Dir(path), "state"),
		Log:                Log{Level: slog.LevelDebug},
		BootMode:           "recovery",
		ProcessMaxAge:      90 * time.Second,
		IdleTimeout:        24 * time.Hour,
		Developer:          Developer{AllowNonLoopback: true, BootID: "simulated-2"},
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
	want := []string{"Listen", "connections.max_connections", "developer.clock", "log.colour", "processes.limit", "tls.cert"}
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
		"developer type":      {`{"developer": true}`, "developer: must be an object"},
		"allow_non_loopback":  {`{"developer": {"allow_non_loopback": "yes"}}`, "developer.allow_non_loopback: must be true or false"},
		"non-loopback listen": {`{"listen": "0.0.0.0:0"}`, "not a loopback address"},
		"boot mode":           {`{"boot_mode": "rescue"}`, "boot_mode: "},
		"boot mode type":      {`{"boot_mode": 1}`, "boot_mode: must be a string"},
		"processes type":      {`{"processes": 30}`, "processes: must be an object"},
		"null containment":    {`{"processes":{"containment":null}}`, "processes.containment: must be a string"},
		"boolean containment": {`{"processes":{"containment":true}}`, "processes.containment: must be a string"},
		"age below zero":      {`{"processes": {"max_age_seconds": -1}}`, "processes.max_age_seconds: "},
		"age with a fraction": {`{"processes": {"max_age_seconds": 0.5}}`, "processes.max_age_seconds: must be a whole number"},
		"age past the limit":  {`{"processes": {"max_age_seconds": 9223372036854775807}}`, "processes.max_age_seconds: "},
		"connections type":    {`{"connections": 60}`, "connections: must be an object"},
		"idle zero":           {`{"connections": {"idle_timeout_seconds": 0}}`, "connections.idle_timeout_seconds: must be from 1 to 86400"},
		"idle past a day":     {`{"connections": {"idle_timeout_seconds": 86401}}`, "connections.idle_timeout_seconds: must be from 1 to 86400"},
		"idle fraction":       {`{"connections": {"idle_timeout_seconds": 1.5}}`, "connections.idle_timeout_seconds: must be a whole number"},
		"idle string":         {`{"connections": {"idle_timeout_seconds": "120"}}`, "connections.idle_timeout_seconds: must be a whole number"},
		"idle null":           {`{"connections": {"idle_timeout_seconds": null}}`, "connections.idle_timeout_seconds: must be a whole number, not null"},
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

// SEC-8: outside developer mode the agent never starts without mutual TLS.
func TestLoadRefusesMissingTLS(t *testing.T) {
	path := writeConfig(t, `{"listen": "127.0.0.1:0", "state_dir": "state"}`)
	_, _, err := Load(Options{Path: path})
	if err == nil || !strings.Contains(err.Error(), "mutual TLS is not configured") {
		t.Errorf("error = %v, want missing TLS error", err)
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

func TestTLSPaths(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key")
	path := writeConfig(t, `{"state_dir":"state","tls":{"certificate":"cert","private_key":`+quote(key)+`,"client_ca":"ca","Client_CA":"other"}}`)
	cfg, unknown, err := Load(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if cfg.Listen != ":8443" || cfg.TLS.Certificate != filepath.Join(dir, "cert") || cfg.TLS.PrivateKey != key || cfg.TLS.ClientCA != filepath.Join(dir, "ca") {
		t.Fatalf("unexpected settings: %+v", cfg)
	}
	if !reflect.DeepEqual(unknown, []string{"tls.Client_CA"}) {
		t.Fatalf("unknown = %v", unknown)
	}
}

func TestTLSSettings(t *testing.T) {
	for _, dev := range []bool{true, false} {
		for _, value := range []string{"null", "false"} {
			path := writeConfig(t, `{"tls":`+value+`}`)
			if _, _, err := Load(Options{Path: path, Dev: dev}); err == nil || !strings.Contains(err.Error(), "tls: must be an object") {
				t.Errorf("tls=%s dev=%t: %v", value, dev, err)
			}
		}
	}
	for _, name := range []string{"certificate", "private_key", "client_ca"} {
		for _, value := range []string{"null", "false", "", `""`} {
			fields := []string{}
			for _, field := range []string{"certificate", "private_key", "client_ca"} {
				if name != field {
					fields = append(fields, quote(field)+`:"path"`)
				} else if value != "" {
					fields = append(fields, quote(field)+":"+value)
				}
			}
			path := writeConfig(t, `{"state_dir":"state","tls":{`+strings.Join(fields, ",")+`}}`)
			for _, dev := range []bool{false, true} {
				_, _, err := Load(Options{Path: path, Dev: dev})
				if dev && (value == "" || value == `""`) {
					if err != nil {
						t.Error(err)
					}
				} else if err == nil || !strings.Contains(err.Error(), "tls."+name+":") {
					t.Errorf("%s=%q dev=%t: %v", name, value, dev, err)
				}
			}
		}
	}
}

func developerContainment() string {
	if runtime.GOOS == "windows" {
		return "job_object"
	}
	return "process_group"
}

func TestContainment(t *testing.T) {
	const base = `{"state_dir":"state","tls":{"certificate":"cert","private_key":"key","client_ca":"ca"},"processes":{`
	for _, dev := range []bool{true, false} {
		want := developerContainment()
		if runtime.GOOS == "linux" && !dev {
			want = "cgroup"
		}
		path := writeConfig(t, base+`}}`)
		cfg, _, err := Load(Options{Path: path, Dev: dev})
		if err != nil || cfg.ProcessContainment != want {
			t.Fatalf("default dev=%t: %+v, %v, want %q", dev, cfg, err, want)
		}
		for _, value := range []string{"cgroup", "process_group", "job_object", "", "CGROUP"} {
			path := writeConfig(t, base+`"containment":`+quote(value)+`}}`)
			cfg, unknown, err := Load(Options{Path: path, Dev: dev})
			if runtime.GOOS == "linux" && (value == "cgroup" || value == "process_group") {
				if err != nil || cfg.ProcessContainment != value || len(unknown) != 0 {
					t.Errorf("containment=%q dev=%t: %+v, unknown %v, error %v", value, dev, cfg, unknown, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "processes.containment:") {
				t.Errorf("containment=%q dev=%t: %v", value, dev, err)
			}
		}
	}
}
