# Replaying two planned disconnects

This experiment uses base `29c167044f451f4a10849eaaf42bb5d1c9124097`.
Use a fresh disposable Ubuntu 24.04 ARM64 VM with systemd, cgroup v2,
noninteractive sudo and no host mounts. Set `guest` to an SSH host alias
for its ordinary user. Forward guest loopback port 29485 to the same
controller loopback port. Use only this VM. The probe pauses and resumes
the main process of the temporary grants service through SSH. The agent
can run commands as the guest user. Destroy the guest after the replay.

Run from the checkout root on macOS with Bash, Go, uv and Python 3.14.
Use assertions throughout. Do not set PYTHONOPTIMIZE.

```bash
set -eo pipefail
umask 077
d=$(mktemp -d)
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$d/agent" ./cmd/remote-agent
uv build --wheel python -o "$d"
uv venv --python 3.14 "$d/env"
uv pip install --python "$d/env/bin/python" "$d"/*.whl
COPYFILE_DISABLE=1 tar -cf - -C "$d" agent -C "$PWD/repeated-disconnect" setup.sh |
  ssh "$guest" 'mkdir -m700 /tmp/grants && tar -C /tmp/grants -xf - && sh /tmp/grants/setup.sh'
ssh "$guest" 'tar -C /tmp/grants -cf - ca.crt client.crt client.key' | tar -C "$d" -xf -
ssh "$guest" 'systemctl is-active grants'
"$d/env/bin/python" repeated-disconnect/probe.py "$d" "$guest" > "$d/results.jsonl"
wc -l "$d/results.jsonl"
```

Require exit zero and 12 rows. Remove the temporary directory including
credentials after saving just the JSON lines. The recorded run used Go
1.27.5, Python 3.14.10, cryptography 51.0.1 and urllib3 2.8.1.

Each row records one attempt. Times and expiries are monotonic seconds
from immediately before submission. Late holds the agent through the
second expiry. Unrelated adds another pause after verified recovery.
The callback is a synthetic progress notification. Every trace entry
checks that its worker is still blocked. The probe discards a successful
marker write reply at the application boundary. It injects no packet loss.
The health timeouts are real. No guest power changes occur.

The serial coordinator accepts only the live fixture's sleep and
hibernation requests. It retains consumed IDs for one invocation. No
controller restart, general scheduler, final-drain request source or
power-state detector is modeled. Requests and action receipts come from
a cooperating workload. Separate SSH access and a per-VM CA stand in for
an external assignment authority. Each trial starts a new simulated
assignment on the test VM. A withdrawal lasts for that trial only.
