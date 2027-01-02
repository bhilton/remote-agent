"""Exit abruptly after saving a known non-aligned download prefix."""

import json
import os
from pathlib import Path
import sys
from remote_agent import Client

spec = json.load(sys.stdin)
cfg = spec["connection"]
for key in ("ca", "key", "cert"):
    cfg[key] = Path(cfg[key])
with (
    Client(**cfg) as c,
    c.files.read(spec["path"]) as stream,
    Path(spec["dest"]).open("xb") as f,
):
    assert stream.end_offset == 32 * 1048576
    left = 8 * 1048576 + 17
    for block in stream:
        left -= f.write(block[:left])
        if not left:
            f.flush()
            os.fsync(f.fileno())
            os._exit(71)
raise AssertionError("source ended before checkpoint")
