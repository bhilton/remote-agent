"""Build the stock control and two timer-rate variants on an ARM64 Mac."""

import json
import os
from pathlib import Path
from subprocess import run
import sys

out = Path(sys.argv[1]).resolve()
env = dict(os.environ, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0")
for rate, scale in (("stock", ""), ("slow", "*2"), ("fast", "/2")):
    replacements = {}
    for path, term in [
        ("internal/runner/supervise.go", "time.NewTimer(timeout)"),
        ("internal/tracker/wait.go", "time.NewTimer(timeout)"),
        ("examples/workload/reference/child.go", "time.Now().Add(limit)"),
    ]:
        if scale:
            source = Path(path).resolve()
            data = source.read_text()
            assert data.count(term) == 1
            dest = out / (rate + source.name)
            dest.write_text(data.replace(term, term[:-1] + scale + ")"))
            replacements[str(source)] = str(dest)
    overlay = out / (rate + ".json")
    overlay.write_text(json.dumps({"Replace": replacements}))
    for binary, package in [
        ("agent", "./cmd/remote-agent"),
        ("tool", "./examples/workload/reference"),
    ]:
        run(
            ["go", "build", "-overlay", overlay, "-o", out / (binary + rate), package],
            env=env,
            check=True,
        )
