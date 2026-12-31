"""Exercise two operation owners and a gated continuation from a Python plugin."""

import os
import subprocess
import sys
import time
from pathlib import Path

exe, folder, mode = sys.argv[1:]
root = Path(folder)
assert Path(sys.prefix) == root / ".venv"


def wait(name):
    """Bound a test barrier."""
    until = time.monotonic() + 10
    while not (root / name).exists():
        if time.monotonic() > until:
            raise TimeoutError(name)
        time.sleep(0.005)


(root / "plugin").write_text(str(os.getpid()))
b = subprocess.Popen([exe, folder, mode, "execB"])
a = subprocess.Popen([exe, folder, mode, "execA"])
status = a.wait(timeout=12)
if status != 0:
    (root / "fault").write_text(str(status))
    wait("ack")
    if mode != "recover":
        sys.exit(1)
    (root / "recover").touch()
    wait("recovered")
(root / "proposed").touch()
wait("allow")
subprocess.run([exe, folder, mode, "execC"], check=True, timeout=4)
wait("finish")
