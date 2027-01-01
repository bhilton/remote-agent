package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"go.yaml.in/yaml/v4"
)

type artifact struct {
	URL    string
	Bytes  int64
	SHA256 string
}

type manifest struct {
	Version                   int
	Target, Entry, Dependency string
	UV, Python, Project       artifact
}

var (
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	artifactName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*$`)
	entryName     = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*\.py$`)
	importName    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

func (m manifest) validate() error {
	if m.Version != 1 || m.Target != runtime.GOOS+"/"+runtime.GOARCH {
		return errors.New("unsupported manifest version or target")
	}
	if !entryName.MatchString(m.Entry) || !importName.MatchString(m.Dependency) {
		return errors.New("invalid entry script or dependency")
	}
	// A bare filename cannot change scheme, authority or parent directory.
	for _, a := range []artifact{m.UV, m.Python, m.Project} {
		if !artifactName.MatchString(a.URL) || !digestPattern.MatchString(a.SHA256) || a.Bytes <= 0 || a.Bytes > 256<<20 {
			return errors.New("invalid artifact name, size or sha256")
		}
	}
	return nil
}

func stage(ctx context.Context, dir, manifestURL, digest string) (entry, dependency string, err error) {
	u, err := url.Parse(manifestURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return "", "", errors.New("expected HTTPS manifest URL without credentials, query or fragment")
	}
	var raw bytes.Buffer
	if err := fetch(ctx, u, &raw, artifact{SHA256: digest}); err != nil {
		return "", "", fmt.Errorf("manifest: %w", err)
	}
	var m manifest
	if err := yaml.Load(raw.Bytes(), &m, yaml.WithKnownFields()); err != nil {
		return "", "", err
	}
	if err := m.validate(); err != nil {
		return "", "", err
	}

	uv := "uv"
	if runtime.GOOS == "windows" {
		uv += ".exe"
	}
	for _, item := range []struct {
		name string
		pin  artifact
	}{{uv, m.UV}, {"python.zip", m.Python}, {"project.zip", m.Project}} {
		src := u.ResolveReference(&url.URL{Path: item.pin.URL})
		dst := filepath.Join(dir, item.name)
		if err := download(ctx, src, dst, item.pin); err != nil {
			return "", "", fmt.Errorf("%s: %w", item.name, err)
		}
	}
	if err := unpack(ctx, dir, "python", ""); err != nil {
		return "", "", fmt.Errorf("python: %w", err)
	}
	if err := unpack(ctx, dir, "project", m.Entry); err != nil {
		return "", "", fmt.Errorf("project: %w", err)
	}
	if err := os.Chmod(filepath.Join(dir, uv), 0700); err != nil {
		return "", "", err
	}
	return m.Entry, m.Dependency, nil
}

func download(ctx context.Context, src *url.URL, path string, pin artifact) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = fetch(ctx, src, f, pin)
	return errors.Join(err, f.Close())
}

func fetch(ctx context.Context, src *url.URL, dst io.Writer, pin artifact) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %s", res.Status)
	}
	// The manifest itself has no pinned length.
	limit := pin.Bytes
	if limit == 0 {
		limit = 64 << 10
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit || (pin.Bytes != 0 && n != pin.Bytes) {
		return errors.New("invalid response size")
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != pin.SHA256 {
		return errors.New("sha256 mismatch")
	}
	return nil
}
