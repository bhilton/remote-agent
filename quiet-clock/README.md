# Quiet command replay

The experiment uses base commit `dd28c533352a7d76d125fdab2f457952c5e2d31c`.
Use a fresh disposable Ubuntu 24.04 ARM64 VM with systemd, delegated
cgroup v2, noninteractive sudo and no shared directories. Forward its loopback TCP ports
29481 through 29483 to the same ports on the macOS controller. The
agents run as the guest user. Use an isolated VM because the client can
execute arbitrary commands as this user.

From the repository root on the controller, with Go, uv and Python
available, set `guest` to the SSH destination for that VM. Use Bash.

```bash
set -eo pipefail
umask 077
d=$(mktemp -d)
python3 quiet-clock/build.py "$d"
uv build --wheel python -o "$d"
uv venv --python 3.14 "$d/env"
uv pip install --python "$d/env/bin/python" "$d"/*.whl
COPYFILE_DISABLE=1 tar -cf - -C "$d" agentstock agentslow agentfast toolstock toolslow toolfast -C "$PWD/quiet-clock" setup.sh |
  ssh "$guest" 'mkdir -m700 /tmp/quiet && tar -C /tmp/quiet -xf - && sh /tmp/quiet/setup.sh'
ssh "$guest" 'tar -C /tmp/quiet -cf - ca.crt client.crt client.key' | tar -C "$d" -xf -
"$d/env/bin/python" quiet-clock/probe.py "$d" > "$d/results.jsonl"
python3 - "$d/results.jsonl" <<'CHECK'
import json, sys
with open(sys.argv[1]) as source:
    rows = [json.loads(line) for line in source]
assert len(rows) == 43
assert all("end" in w and "state" in w for r in rows for w in r.get("waits", []))
CHECK
```

Require exit zero and complete waits in all 43 rows. A worker still
waiting at serialization can leave an incomplete trace. Discard such a run. Destroy the VM and remove the temporary
directory including credentials. Publish only the JSON lines and probe
sources. The recorded run used Go 1.27.5, Python 3.14.10, cryptography
51.0.1 and urllib3 2.8.1. Timing guards detect unsuitable runs here.
They are local experiment checks, not product latency requirements.

All times are seconds from the controller's monotonic clock. For the
supervised rows, zero precedes the call to supervise. Wait end records
the client return or exception before any artificial hold. Overlapping
waits can finish after the supervisor returns. A connections count
records socket.connect calls during that wait. The first two waits in
retry and held use one client with a short read timeout. The following
wait uses the original submission client. Observed and expired come
from the supervisor. Outcome, reason, code, cleanup and byte counts
come from a separate final GET. Calibration measures start through wait
with no supervisor. The stock build has an empty overlay. Slow doubles
three timer durations and fast halves them. The VM clock stays unchanged.
