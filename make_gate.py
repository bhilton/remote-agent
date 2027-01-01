"""Build a disposable Windows agent with a deterministic pre-assignment gate."""

import json
import subprocess
import sys
import tempfile
from pathlib import Path

GATE = r"""
    target := job
    if _, e := os.Stat(filepath.Join(cmd.Dir, "instrument")); e == nil {
        // This command is still CREATE_SUSPENDED. Give the observer time
        // to pin both processes, without duplicating the job handle.
        path := filepath.Join(cmd.Dir, "suspended")
        pair := fmt.Sprintf("%d %d", os.Getpid(), pid)
        if e := os.WriteFile(path+".tmp", []byte(pair), 0600); e != nil {
            panic(e)
        }
        if e := os.Rename(path+".tmp", path); e != nil {
            panic(e)
        }
        deadline := time.Now().Add(30 * time.Second)
        for {
            if _, e := os.Stat(filepath.Join(cmd.Dir, "reject")); e == nil {
                break
            }
            if time.Now().After(deadline) {
                panic("observer missed pre-assignment gate")
            }
            time.Sleep(10 * time.Millisecond)
        }
        // Exercise the real AssignProcessToJobObject failure and abandon
        // path. Retain the valid job for the original close on error.
        target = 0
    }
    command, err := assignToJob(target, pid)
"""


def build(destination: Path) -> None:
    """Replace a single call with a temporary go build overlay."""
    path = Path("internal/runner/tree_windows.go").resolve()
    source = path.read_text()
    anchor = "command, err := assignToJob(job, pid)"
    assert source.count(anchor) == 1
    text = source.replace(anchor, GATE).replace(
        '"os/exec"', '"os/exec"\n"os"\n"path/filepath"\n"time"'
    )
    with tempfile.TemporaryDirectory() as folder:
        instrumented = Path(folder) / path.name
        instrumented.write_text(text)
        overlay = Path(folder) / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(path): str(instrumented)}}))
        subprocess.run(
            [
                "go",
                "build",
                "-overlay",
                str(overlay),
                "-o",
                str(destination),
                "./cmd/remote-agent",
            ],
            check=True,
        )


if __name__ == "__main__":
    build(Path(sys.argv[1]))
