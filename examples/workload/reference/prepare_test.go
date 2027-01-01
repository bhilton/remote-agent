package main_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func build(t *testing.T) string {
	t.Helper()
	if prebuilt := os.Getenv("WORKLOAD_BINARY"); prebuilt != "" {
		return prebuilt
	}
	bin := filepath.Join(t.TempDir(), "workload.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	return bin
}

func TestDigestBeforeParsing(t *testing.T) {
	bin := build(t)
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, "invalid: [")
	}))
	defer s.Close()
	dir := filepath.Join(t.TempDir(), "attempt")
	cmd := exec.Command(bin, "prepare", "--attempt", "test", "--workspace", dir, "--manifest", s.URL+"/workload.yaml", "--sha256", fmt.Sprintf("%x", sha256.Sum256(nil)), "--timeout", "10s")
	if out, err := cmd.CombinedOutput(); err == nil || requests.Load() != 1 || !strings.Contains(strings.ToLower(string(out)), "sha256") {
		t.Fatalf("expected digest failure first: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "ready.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected readiness", err)
	}
}

// Run from a disposable delegated service or job with a real local artifact set.
func TestPreparedRuntime(t *testing.T) {
	source := os.Getenv("WORKLOAD_FIXTURES")
	if source == "" {
		t.Skip("set WORKLOAD_FIXTURES to the absolute fixture directory")
	}
	bin := build(t)
	for _, id := range []string{"one", "two"} {
		t.Run(id, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "new attempt")
			files := map[string]string{"uv": "uv", "python": "python.zip", "project": id + ".zip"}
			manifest := fmt.Sprintf("version: 1\ntarget: %s/%s\nentry: plugin.py\ndependency: sample_dependency\n", runtime.GOOS, runtime.GOARCH)
			for _, key := range []string{"uv", "python", "project"} {
				name := files[key]
				b, err := os.ReadFile(filepath.Join(source, name))
				if err != nil {
					t.Fatal(err)
				}
				manifest += fmt.Sprintf("%s: {url: %s, bytes: %d, sha256: %x}\n", key, name, len(b), sha256.Sum256(b))
			}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
			var count atomic.Int32
			paths := make(chan string, 8)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				select {
				case paths <- r.URL.Path:
				default:
				}
				if r.URL.Path == "/workload.yaml" {
					fmt.Fprint(w, manifest)
					return
				}
				http.FileServer(http.Dir(source)).ServeHTTP(w, r)
			}))
			defer s.Close()
			cmd := exec.Command(bin, "prepare", "--attempt", id, "--workspace", dir, "--manifest", s.URL+"/workload.yaml", "--sha256", digest, "--timeout", "2m")
			cmd.Dir = root
			cmd.Env = []string{"HOME=" + root, "PATH=" + root, "SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + root, "TMP=" + root}
			out, err := cmd.CombinedOutput()
			s.Close()
			if err != nil || count.Load() != 4 {
				t.Fatalf("prepare (%d requests): %v %s", count.Load(), err, out)
			}
			close(paths)
			seen := map[string]bool{}
			for path := range paths {
				seen[path] = true
			}
			for _, name := range []string{"workload.yaml", "uv", "python.zip", id + ".zip"} {
				if !seen["/"+name] {
					t.Fatal("missing request", name)
				}
			}
			var ready struct {
				Version            int
				Attempt            string `json:"attempt_id"`
				Digest             string `json:"manifest_sha256"`
				Interpreter, Entry string
			}
			b, err := os.ReadFile(filepath.Join(dir, "ready.json"))
			if err != nil || json.Unmarshal(b, &ready) != nil || ready.Version != 1 || ready.Attempt != id || ready.Digest != digest || ready.Entry != "project/plugin.py" || !strings.HasPrefix(ready.Interpreter, "project/.venv/") || !filepath.IsLocal(ready.Interpreter) {
				t.Fatalf("bad readiness: %s %v", b, err)
			}
			check := exec.Command(filepath.Join(dir, ready.Interpreter), "-I", "-c", "import sys, workload_sdk, sample_dependency, pathlib; assert pathlib.Path(sys.base_prefix).samefile(sys.argv[2]); print(pathlib.Path(sys.argv[1]).read_text().strip())", filepath.Join(dir, ready.Entry), filepath.Join(dir, "python"))
			check.Dir = t.TempDir()
			check.Env = cmd.Env
			if out, err := check.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "# "+id {
				t.Fatalf("offline: %v %s", err, out)
			}
		})
	}
}
