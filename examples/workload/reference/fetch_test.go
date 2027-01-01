package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func pinArtifact(name string, data []byte) artifact {
	return artifact{URL: name, Bytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
}

func fixtureManifest(inputs map[string][]byte) string {
	s := fmt.Sprintf("version: 1\ntarget: %s/%s\nentry: plugin.py\ndependency: sample_dependency\n", runtime.GOOS, runtime.GOARCH)
	for _, name := range []string{"uv", "python", "project"} {
		p := pinArtifact(name, inputs[name])
		s += fmt.Sprintf("%s: {url: %s, bytes: %d, sha256: %s}\n", name, name, p.Bytes, p.SHA256)
	}
	return s
}

func stageFixture(t *testing.T) (manifestURL, digest string) {
	t.Helper()
	inputs := map[string][]byte{
		"uv":      []byte("example"),
		"python":  fixtureZip(t, "bin/python3"),
		"project": fixtureZip(t, "plugin.py", "pyproject.toml", "uv.lock", "wheels/", "wheels/one.whl"),
	}
	data := fixtureManifest(inputs)
	inputs["workload.yaml"] = []byte(data)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := inputs[strings.TrimPrefix(r.URL.Path, "/assets/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/assets/workload.yaml", pinArtifact("", []byte(data)).SHA256
}

func TestVerifiedInputs(t *testing.T) {
	manifestURL, digest := stageFixture(t)
	dir := t.TempDir()
	entry, dep, err := stage(t.Context(), dir, manifestURL, digest)
	if err != nil || entry != "plugin.py" || dep != "sample_dependency" {
		t.Fatalf("stage: %s %s %v", entry, dep, err)
	}
	for _, file := range []string{"project/plugin.py", "project/wheels/one.whl", "python/bin/python3"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManifestRejectedBeforeArtifacts(t *testing.T) {
	s := fixtureManifest(map[string][]byte{"uv": {1}, "python": {2}, "project": {3}})
	for name, data := range map[string]string{
		"multiple":       s + "---\nversion: 1\n",
		"duplicate":      s + "version: 1\n",
		"unknown":        s + "extra: true\n",
		"version":        strings.Replace(s, "version: 1", "version: 2", 1),
		"target":         strings.Replace(s, "target: ", "target: other", 1),
		"malformed":      "{",
		"entry":          strings.Replace(s, "plugin.py", "../plugin.py", 1),
		"dependency":     strings.Replace(s, "sample_dependency", "../pkg", 1),
		"artifact":       strings.Replace(s, "url: project", "url: ../project", 1),
		"large input":    strings.Replace(s, "bytes: 1", "bytes: 268435457", 1),
		"large manifest": s + strings.Repeat(" ", 64<<10),
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				io.WriteString(w, data)
			}))
			defer server.Close()
			_, _, err := stage(t.Context(), t.TempDir(), server.URL, pinArtifact("", []byte(data)).SHA256)
			if err == nil || calls.Load() != 1 {
				t.Fatalf("calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestSingleOrigin(t *testing.T) {
	var calls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer other.Close()
	data := strings.Replace(fixtureManifest(map[string][]byte{"uv": {1}, "python": {2}, "project": {3}}), "url: uv", "url: "+other.URL, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, 302)
			return
		}
		io.WriteString(w, data)
	}))
	defer server.Close()
	for _, u := range []string{server.URL + "/redirect", server.URL, strings.Replace(other.URL, "://", "://name@", 1)} {
		if _, _, err := stage(t.Context(), t.TempDir(), u, pinArtifact("", []byte(data)).SHA256); err == nil {
			t.Fatalf("accepted %s", u)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("request reached second origin")
	}
}

func TestArtifactTransfer(t *testing.T) {
	for _, body := range []string{"ab", "abcd", "bad"} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
			defer server.Close()
			src, _ := url.Parse(server.URL)
			pin := pinArtifact("uv", []byte("abc"))
			if err := fetch(t.Context(), src, io.Discard, pin); err == nil {
				t.Fatal("accepted truncated, oversized or corrupt input")
			}
			pin = pinArtifact("uv", []byte(body))
			pin.Bytes++
			if err := fetch(t.Context(), src, io.Discard, pin); err == nil {
				t.Fatal("accepted wrong length with correct digest")
			}
		})
	}
}

func TestCancelTransfer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "a")
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	src, _ := url.Parse(server.URL)
	err := fetch(ctx, src, io.Discard, pinArtifact("uv", []byte("abc")))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected interrupted transfer, got %v", err)
	}
}
