package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInstallerIsolation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("UV_PROJECT_ENVIRONMENT", "outside")
	t.Setenv("PYTHONPATH", "outside")
	count := 0
	_, err := install(t.Context(), dir, "sample_dependency", func(_ context.Context, cmd *exec.Cmd) error {
		count++
		if !strings.HasPrefix(cmd.Path, dir+string(filepath.Separator)) || cmd.Dir != filepath.Join(dir, "project") {
			t.Fatalf("unexpected launch: %s in %s", cmd.Path, cmd.Dir)
		}
		if slices.Contains(cmd.Env, "PYTHONPATH=outside") || slices.Contains(cmd.Env, "UV_PROJECT_ENVIRONMENT=outside") || !slices.Contains(cmd.Env, "UV_PROJECT_ENVIRONMENT="+filepath.Join(dir, "project", ".venv")) {
			t.Fatalf("unexpected environment: %v", cmd.Env)
		}
		if count == 2 {
			for _, flag := range []string{"--offline", "--locked", "--no-build", "--no-cache", "--no-index", "--no-install-workspace", "--no-python-downloads", "--no-editable", "--no-config"} {
				if !slices.Contains(cmd.Args, flag) {
					t.Fatalf("missing %q in %v", flag, cmd.Args)
				}
			}
		} else if !slices.Contains(cmd.Args, "-I") {
			t.Fatalf("interpreter not isolated: %v", cmd.Args)
		}
		return nil
	})
	if err != nil || count != 3 {
		t.Fatalf("ran %d commands: %v", count, err)
	}
}

func TestProjectSourcePolicy(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("source policy test needs Python with tomllib")
	}
	if err := exec.Command(python, "-I", "-c", "import tomllib").Run(); err != nil {
		t.Skip("source policy test needs tomllib")
	}
	const project = `[project]
name="sample"
version="1"
dependencies=["pkg","workload-sdk"]
[tool.uv.sources]
workload-sdk={path="wheels/sdk.whl"}
pkg={path="wheels/pkg.whl"}
`
	const lock = `[[package]]
source={virtual="."}
[[package]]
source={path="wheels/pkg.whl"}
`
	const backend = `[build-system]
requires=[]
build-backend="hook"
backend-path=["."]
`
	for _, tc := range []struct {
		name, project, lock string
		valid               bool
	}{
		{"virtual", project, lock, true},
		{"undeclared import", strings.ReplaceAll(project, "pkg", "alt"), lock, false},
		{"missing sdk", strings.ReplaceAll(project, "workload-sdk", "other"), lock, false},
		{"build hook", project + backend, lock, false},
		{"editable", project, strings.Replace(lock, "virtual", "editable", 1), false},
		{"outside wheel", strings.Replace(project, "wheels/pkg", "../pkg", 1), lock, false},
		{"workspace", project + "[tool.uv.workspace]\nmembers=[]\n", lock, false},
		{"source archive", project, strings.Replace(lock, "pkg.whl", "pkg.tar.gz", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "project")
			if err := os.MkdirAll(filepath.Join(src, "wheels"), 0700); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{"pyproject.toml": tc.project, "uv.lock": tc.lock, "wheels/pkg.whl": "", "wheels/sdk.whl": "", "wheels/alt.whl": "", "hook.py": "open('executed', 'w').close()"} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			stop := errors.New("reached uv")
			_, err := install(t.Context(), dir, "pkg", func(_ context.Context, cmd *exec.Cmd) error {
				calls++
				if calls > 1 {
					return stop
				}
				cmd.Path = python
				cmd.Args[0] = python
				return cmd.Run()
			})
			if errors.Is(err, stop) != tc.valid || err == nil {
				t.Fatalf("valid=%t got %v", tc.valid, err)
			}
			if _, err := os.Stat(filepath.Join(src, "executed")); !os.IsNotExist(err) {
				t.Fatal("build hook executed")
			}
		})
	}
}
