# Try a published release on Ubuntu

Run the agent and its Python controller on one disposable **Ubuntu 24.04
ARM64** machine. You'll verify both versions, read command output and
recover a submission after the client loses its reply. The agent uses
mutual TLS on loopback and Linux cgroup containment.

Use an ordinary account with sudo access, systemd, cgroup v2, an
executable `/var/tmp`, uv and an authenticated GitHub CLI with
`gh release verify-asset`. Allow downloads of Python and wheel dependencies.
No checkout, Go toolchain or project lockfile is needed. Run the blocks
in order in one Bash shell. Stop on any failure.

## Get the files

Use a fresh private directory. Choose one exact stable [release](release.md)
for both components. The [recorded rehearsal](experiments/2026-12-installation.md)
used `0.1.2`.

```bash
umask 077
work=$(mktemp -d /var/tmp/remote-agent.XXXXXXXX) && cd "$work"
version=0.1.2
repo=bhilton/remote-agent
wheel="remote_agent_client-$version-py3-none-any.whl"
gh release download "v$version" -R "$repo" -p remote-agent-linux-arm64 -p "$wheel"
gh release verify-asset "v$version" remote-agent-linux-arm64 -R "$repo"
gh release verify-asset "v$version" "$wheel" -R "$repo"
```

You can also download and verify on a trusted workstation. Transfer the
two files and compare their SHA-256 digests with the verified originals
before installing.

Save [generate_credentials.py](../examples/installation/generate_credentials.py)
and [verify_installation.py](../examples/installation/verify_installation.py)
in the same directory. Open this guide at a trusted commit or tag that
contains it and use **Download raw file** on each linked example.
Review them before running. The release verification covers the two
assets only. The examples are source files and first appeared after
`v0.1.2`.

```bash
install -m 700 remote-agent-linux-arm64 remote-agent
uv venv --python 3.14 .venv
uv pip install --python .venv/bin/python "./remote_agent_client-$version-py3-none-any.whl"
.venv/bin/python generate_credentials.py credentials
```

## Configure mutual TLS

The generator refuses an existing destination. It creates two independent
issuers, discards their signing keys and writes credentials valid for
24 hours. Keep the files private. Both unencrypted keys are accessible to
commands running as this account. Run only trusted commands here.

| Directory | Identity | Trusts |
| --- | --- | --- |
| `credentials/agent` | `agent.crt`, `agent.key` | `client-ca.crt` |
| `credentials/controller` | `client.crt`, `client.key` | `agent-ca.crt` |

For deployment, provision each side separately. Every trusted client
has full access. The client checks the issuing CA without matching the
hostname. Confirm the assigned machine independently and keep that
assignment stable. See [mutual TLS](configuration.md#mutual-tls).

Paths below resolve relative to the configuration file. Port zero asks
the OS for an available port.

```bash
cat > agent.json <<'JSON'
{
  "listen": "127.0.0.1:0",
  "state_dir": "state",
  "tls": {
    "certificate": "credentials/agent/agent.crt",
    "private_key": "credentials/agent/agent.key",
    "client_ca": "credentials/agent/client-ca.crt"
  }
}
JSON
```

## Start a temporary service

Use sudo to create the unit. The agent and commands run as your user.
Delegation lets the agent manage command trees. Without delegation,
check [containment](configuration.md#command-containment) before
proceeding. The weaker `process_group` mode requires an explicit choice
and won't pass this check.

```bash
unit="$(basename "$PWD").service"
sudo systemd-run --collect --unit="$unit" --uid="$(id -u)" \
  --property=Type=exec --property=Restart=no \
  --property=Delegate=yes --property=KillMode=process \
  -- "$PWD/remote-agent" serve --config "$PWD/agent.json"

timeout 15 sh -ec 'until test -s state/agent/listen.json; do sleep 0.1; done'
systemctl show "$unit" -p ActiveState -p MainPID -p Delegate -p KillMode
cat state/agent/listen.json
```

Expect `active`, `Delegate=yes` and `KillMode=process`. Check that
`MainPID` matches `pid` in the file. The file survives shutdown, so start
with empty state and check the authenticated start time too. For startup
errors, inspect `sudo journalctl -u "$unit"` and `state/agent/`.

## Run and recover a command

```bash
.venv/bin/python verify_installation.py --version "$version"
```

The verifier checks the installed wheel and serving version, start time,
platform, user, mode, instance ID and readiness before submitting work.
Here's the central call with the inspected instance and an open client.

```python
request = StartRequest(
    request_id=new_request_id(),
    expected_instance_id=instance,
    script="echo ready && echo diagnostic >&2",
    timeout_seconds=15,
)
result = agent.processes.start(request, wait_seconds=10, include_output=True)
```

Expect zero exit status, `ready` on stdout and `diagnostic` on stderr.
The verifier checks both complete streams and confirms cleanup.

The **second** command appends a line to a new file, sleeps four seconds
and prints `recovered`. A one-second client read timeout is intentional.
The agent keeps working. Before repeating the request, the verifier
checks for one line and records the listed process ID. It then repeats
the original request and checks the same ID, result, single line and
readiness. Look for **Installation verified**.

In a [controller](../python/README.md), save the original request before
sending it. If you know the process ID, look it up directly. To recover
an ambiguous submission, keep the original request and instance ID
unchanged. A refusal cannot rule out earlier execution. After removal or
expiry the record can no longer prevent a second execution.

## Stop and clean up

`KillMode=process` allows runners to survive the agent. Check
`systemd-cgls --unit="$unit"` for the agent alone before stopping.
If verification failed, inspect outstanding work first. Keep the state
until work has settled or discard the whole disposable machine.

```bash
sudo systemctl stop "$unit"
systemctl is-active "$unit"
```

Expect `inactive` with a nonzero status. The transient unit may already
have been collected. Leave the directory and delete only the private
work directory you created, including keys, state and output. For a
persistent service, follow the [configuration reference](configuration.md).
