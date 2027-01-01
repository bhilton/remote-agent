package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// uv's no-build flag still permits some first-party builds. Restrict the
// project to a virtual root and direct local wheels before invoking uv.
const checkProject = `
import re, sys, tomllib
from pathlib import Path

def require(ok):
    if not ok:
        raise SystemExit("expected standalone project with only local wheel sources")

def wheel(source):
    require(source.keys() == {"path"})
    path = source["path"]
    require(re.fullmatch(r"wheels/[A-Za-z0-9_.+-]+\.whl", path) and Path(path).is_file())

data = tomllib.loads(Path("pyproject.toml").read_text(encoding="utf-8"))
require(data.keys() == {"project", "tool"} and data["tool"].keys() == {"uv"})
project = data["project"]
require(project.keys() <= {"name", "version", "requires-python", "dependencies"})
uv = data["tool"]["uv"]
require(uv.keys() == {"sources"})
sources = uv["sources"]
require(set(project["dependencies"]) == sources.keys())
# A successful stdlib import alone cannot prove a wheel was declared.
names = {name.lower().replace("-", "_") for name in sources}
require(sys.argv[1] != "workload_sdk" and {"workload_sdk", sys.argv[1]} <= names)
for source in sources.values():
    wheel(source)

lock = tomllib.loads(Path("uv.lock").read_text(encoding="utf-8"))
roots = 0
for package in lock["package"]:
    source = package["source"]
    if source == {"virtual": "."}:
        roots += 1
    else:
        wheel(source)
require(roots == 1)
`

const checkImports = `
import sys, importlib
from pathlib import Path
base, env, dependency = sys.argv[1:]
if not Path(sys.base_prefix).samefile(base) or not Path(sys.prefix).samefile(env):
    raise SystemExit("wrong interpreter or environment")
for name in ("workload_sdk", dependency):
    module = importlib.import_module(name)
    if not Path(module.__file__).resolve().is_relative_to(Path(env).resolve()):
        raise SystemExit("import outside the prepared environment")
`

func preparedInterpreter() string {
	if runtime.GOOS == "windows" {
		return "project/.venv/Scripts/python.exe"
	}
	return "project/.venv/bin/python"
}

func privateEnv(home string) []string {
	env := []string{"HOME=" + home, "TMPDIR=" + home}
	if runtime.GOOS == "windows" {
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"), "USERPROFILE="+home, "APPDATA="+home, "LOCALAPPDATA="+home, "TEMP="+home, "TMP="+home)
	}
	return env
}

func install(ctx context.Context, dir, dependency string, run func(context.Context, *exec.Cmd) error) (string, error) {
	// Even with --no-config, uv discovers workspace members in ancestors
	// and could consult the enclosing project's lock instead of ours.
	if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[tool.uv.workspace]\nexclude = [\"project\"]\n"), 0600); err != nil {
		return "", err
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		return "", err
	}
	project := filepath.Join(dir, "project")
	venv := filepath.Join(project, ".venv")
	base := filepath.Join(dir, "python")
	interpreter := preparedInterpreter()
	python, uv := "bin/python3", "uv"
	if runtime.GOOS == "windows" {
		python, uv = "python.exe", "uv.exe"
	}
	env := append(privateEnv(home), "UV_PROJECT_ENVIRONMENT="+venv)
	child := func(path string, args ...string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		cmd := exec.Command(path, args...)
		cmd.Dir, cmd.Env = project, env
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return run(ctx, cmd)
	}
	runtimePython := filepath.Join(base, python)
	if err := child(runtimePython, "-I", "-B", "-c", checkProject, dependency); err != nil {
		return "", fmt.Errorf("verify wheel sources: %w", err)
	}
	if err := child(filepath.Join(dir, uv), "sync", "--python", runtimePython,
		"--locked", "--offline", "--no-index", "--no-build", "--no-editable", "--no-install-workspace",
		"--no-python-downloads", "--no-cache", "--no-config"); err != nil {
		return "", fmt.Errorf("uv sync: %w", err)
	}
	if err := child(filepath.Join(dir, interpreter), "-I", "-B", "-c", checkImports, base, venv, dependency); err != nil {
		return "", fmt.Errorf("check imports: %w", err)
	}
	return interpreter, nil
}
