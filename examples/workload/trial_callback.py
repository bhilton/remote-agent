"""Record callback entry independently of eventual delivery."""

import os
import sys
import time
from pathlib import Path
from threading import Event

root = Path(sys.argv[1])
for i, line in enumerate(sys.stdin.buffer):
    if i == 0:
        marker = root / "entry.tmp"
        marker.write_text(f"{os.getpid()} {time.monotonic_ns()}")
        marker.rename(root / "entry")
        if sys.argv[2] == "stall":
            Event().wait()
    with (root / "delivered").open("ab") as saved:
        saved.write(line)
