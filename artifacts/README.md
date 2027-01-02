# Artifact collection replay

The [workflow](../.github/workflows/artifacts.yml) builds an unmodified
agent and matching Python wheel from base `b1ab1c408aea1a298d09deebdff49f6218fc7cde`.
[Hosted run](https://github.com/bhilton/remote-agent/actions/runs/53237265462)
used revision `4ac8786ca51ddaca0e091518467a54bfaca0885b` on Ubuntu
24.04 x86-64 and Windows Server 2022 and 2025. Require successful job
exits as well as complete output. The workflow saves partial results on
failure. Recorded Windows JSON lines are normalized to LF.

For the remote ARM64 variant use a disposable Ubuntu 24.04 ARM64 VM
with systemd, delegated cgroups, noninteractive sudo and no host mounts.
Set `guest` to the SSH alias for its ordinary user and forward guest
loopback port 29488 to controller loopback port 29488. Run from the
checkout root with Bash on macOS, Go, uv and Python assertions enabled.
The recorded remote run used Go 1.27.5 and controller Python 3.14.10.

```bash
set -eo pipefail
umask 077
d=$(mktemp -d)
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$d/agent" ./cmd/remote-agent
uv build --wheel python -o "$d"
uv venv --python 3.14 "$d/env"
uv pip install --python "$d/env/bin/python" "$d"/*.whl
COPYFILE_DISABLE=1 tar -cf - -C "$d" agent -C "$PWD/artifacts" setup.sh |
  ssh "$guest" 'mkdir -m700 /tmp/artifact252 && tar -C /tmp/artifact252 -xf - && sh /tmp/artifact252/setup.sh'
ssh "$guest" 'tar -C /tmp/artifact252 -cf - ca.crt client.crt client.key' | tar -C "$d" -xf -
ssh "$guest" 'systemctl is-active artifact252'
"$d/env/bin/python" artifacts/probe.py "$d" guest
mv "$d/rows.jsonl" "$d/ubuntu-arm64.jsonl"
```

For the delayed comparison keep that same log tree. Use only a disposable
guest with the default noqueue loopback configuration. Apply netem only
to IPv4 TCP packets from the test service port. Confirm the delayed queue
handled traffic. The recorded run delayed 1,404 packets with zero drops.

```bash
(
  set -e
  ssh "$guest" 'sudo tc qdisc add dev lo root handle 1: prio bands 3 priomap 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0'
  trap 'ssh "$guest" "sudo tc qdisc del dev lo root"' EXIT
  ssh "$guest" 'set -e
    sudo tc qdisc add dev lo parent 1:3 handle 30: netem delay 5ms
    sudo tc filter add dev lo protocol ip parent 1: prio 1 u32 match ip protocol 6 0xff match ip sport 29488 0xffff flowid 1:3'
  "$d/env/bin/python" artifacts/probe.py "$d" guest delayed
  ssh "$guest" 'tc -s qdisc show dev lo'
  mv "$d/rows.jsonl" "$d/ubuntu-arm64-delay.jsonl"
)
python3 artifacts/data/verify.py "$d"/*.jsonl
```

Require zero exit. Save just the JSON lines, remove the temporary directory
including credentials and destroy the VM. Check the archived observations
with `python3 artifacts/data/verify.py artifacts/data/*.jsonl`. The two
numbers per row are medians in milliseconds for serial files and tar.
Connections counts socket connection attempts on the timed path only.
Discarded counts bytes yielded before the archive error. Received counts
the suffix saved after the checkpoint. The data alone cannot prove the
member checks or checkpoint write. See the assertions in the probe and
downloader.
