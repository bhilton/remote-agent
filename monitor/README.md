# Background CSV monitor replay

The [workflow](../.github/workflows/monitor.yml) builds an unmodified agent
and wheel from base `8b84829fe0bd9b76438e0bccc10c348e0d56c7c4` with
only scratch files added in this branch. It uses loopback mutual TLS,
an installed Python 3.14 client, and independent command IDs. Use the
workflow steps on disposable hosts only. The monitor and witness use the
base Python interpreter. The controller uses the virtual environment.

For the remote ARM64 variant use a disposable Ubuntu 24.04 ARM64 VM
with cgroup v2, systemd, noninteractive sudo and no shared directories.
Set `guest` to the SSH host alias for an ordinary guest user. Forward
guest loopback port 29486 to the same controller loopback port. From
the checkout root on macOS use Bash with Go, uv and assertions enabled.

```bash
set -eo pipefail
umask 077
d=$(mktemp -d)
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$d/agent" ./cmd/remote-agent
uv build --wheel python -o "$d"
uv venv --python 3.14 "$d/env"
uv pip install --python "$d/env/bin/python" "$d"/*.whl
COPYFILE_DISABLE=1 tar -cf - -C "$d" agent -C "$PWD/monitor" setup.sh |
  ssh "$guest" 'mkdir -m700 /tmp/monitor && tar -C /tmp/monitor -xf - && sh /tmp/monitor/setup.sh'
ssh "$guest" 'tar -C /tmp/monitor -cf - ca.crt client.crt client.key' | tar -C "$d" -xf -
ssh "$guest" 'systemctl is-active monitor'
"$d/env/bin/python" monitor/probe.py "$d" guest
python3 monitor/data/verify.py "$d/rows.jsonl"
```

Require exit zero and 15 rows. Save only rows.jsonl. Destroy the guest
and remove the temporary directory with its credentials. The recorded
ARM64 run used Go 1.27.5 and CPython 3.14.10 on the controller.

Run `python3 monitor/data/verify.py monitor/data/*.jsonl` against the
saved observations. Each row includes the entire final CSV and the
stop acknowledgment state. A null cleanup field provides no tree
assurance. The witness successfully acquired the separate writer lock
after the monitor finished and read identical CSV bytes. The probe
deliberately creates an unterminated trailer in torn mode. It does
not interrupt a particular filesystem write or test crash durability.

[Hosted run](https://github.com/bhilton/remote-agent/actions/runs/53233966562)
used revision `022e78fa29ffa5237c9ccf071a948608eb2ad4c6` on Ubuntu
24.04 x86-64 and Windows Server 2022 and 2025. The ARM64 trial used
the same probe files on the separate VM. Windows JSON lines use LF
in the archive. Embedded CSV bytes are unchanged.
