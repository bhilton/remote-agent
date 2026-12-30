"""Run the native timeout fixture only while the installed client is closed."""

import subprocess
import sys
from pathlib import Path
from time import monotonic, sleep


def main() -> None:
    """Signal completion only after the executor exits and forward its code."""
    binary, directory = sys.argv[1:]
    root = Path(directory)
    deadline = monotonic() + 20
    while not (root / "release").exists():
        if monotonic() >= deadline:
            raise TimeoutError("submitting client did not release executor")
        sleep(0.02)
    run = subprocess.run(
        [
            binary,
            "--workload",
            root / "workload.json",
            "--output-dir",
            root / "output",
        ],
        check=False,
    )
    (root / "done").touch()
    sys.exit(run.returncode)


if __name__ == "__main__":
    main()
