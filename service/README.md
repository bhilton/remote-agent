# Background server replay

The [workflow](../.github/workflows/service.yml) builds the agent and
wheel from base `60c30a1aa4366cf05f59f9f0c515c5ab2b623f26` with the
probe isolated on this branch. Use disposable machines. The agent uses
mutual TLS. The test services use plain TCP on loopback, with a fresh
nonce and invocation identity for correlation. They are fixtures for
trusted environments and do not authenticate callers.

For the remote run use a fresh Ubuntu 24.04 ARM64 Lima VM with systemd,
cgroup v2, noninteractive sudo, no shared directories and automatic
loopback forwarding. Forward port 29487 and each guest-assigned listener
to the identical controller port. Set `guest` to the SSH alias for its
ordinary user. Run from the checkout root on macOS in Bash with Go,
uv and Python assertions enabled.

```bash
set -eo pipefail
umask 077
d=$(mktemp -d)
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$d/agent" ./cmd/remote-agent
uv build --wheel python -o "$d"
uv venv --python 3.14 "$d/env"
uv pip install --python "$d/env/bin/python" "$d"/*.whl
COPYFILE_DISABLE=1 tar -cf - -C "$d" agent -C "$PWD/service" setup.sh |
  ssh "$guest" 'mkdir -m700 /tmp/server251 && tar -C /tmp/server251 -xf - && sh /tmp/server251/setup.sh'
ssh "$guest" 'tar -C /tmp/server251 -cf - ca.crt client.crt client.key' | tar -C "$d" -xf -
ssh "$guest" 'systemctl is-active server251'
"$d/env/bin/python" service/probe.py "$d" guest
python3 service/data/verify.py "$d/rows.jsonl"
```

Require exit zero and 18 rows. Save only rows.jsonl. Remove the temporary
directory with credentials and destroy the guest. The ARM64 run used Go
1.27.5 and Python 3.14.10 on the controller.

Run `python3 service/data/verify.py service/data/*.jsonl` on recorded
rows. Worker codes 71 through 74 are intentional abrupt exits from the
host client. The exit field is the target process code. A null after_loss
means the worker completed normally. Rebind reports the target-side
sibling's attempt to listen on the same endpoint after completion.
The fixture uses a 50-second backstop, independent of agent deadlines.

The probe aborts on an unexpected observation. Its negative identity
checks and live busy-port checks are enforced by assertions. Only the
selected outcomes are exported. On a failed trial rely on the disposable
host teardown, not the script, for final isolation.

[Hosted run](https://github.com/bhilton/remote-agent/actions/runs/53235409428)
used `e562d13c8e9722b0d6de205ae33edbe271850269` on Ubuntu 24.04 x86-64
and Windows Server 2022 and 2025. The ARM64 probe used the same files.
Windows JSON lines are stored with LF line endings.
