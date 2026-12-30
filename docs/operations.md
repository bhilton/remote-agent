# Deploy and operate Remote Agent

Use this guide for a fresh installation on a dedicated test machine.
For a disposable trial on one host, [try a published release](installation.md).
If records or log cursors must survive a release change, follow the
[retained-state checklist](state-compatibility.md) before deployment.
Never overwrite a running installation or reuse an unverified state directory.

## Choose a deployment

Choose the account and storage **before the first start**. Every trusted
client can run commands and access files with the agent's privileges.
Use an ordinary account unless the work requires more access.

| Target and launch | Account | State | Expected containment |
| --- | --- | --- | --- |
| [Ubuntu service with local state](#ubuntu-with-local-state) | Dedicated user or root | On the OS volume | `cgroup` |
| [Ubuntu with persistent state](#ubuntu-with-persistent-state) | Root | Separate normal and rescue directories on one persistent volume | `cgroup` |
| [Windows foreground process](#windows) | Intended desktop user | Private local directory | `job_object` |

The Ubuntu procedures require sudo, systemd and cgroup v2. The service
is headless. For interactive tests, run the agent
inside the intended desktop session. Keep the executable in place while
the agent serves. It starts each runner from that same file.

## Obtain the release files

On a trusted workstation with Bash and authenticated GitHub CLI, use a
fresh staging directory. Set the release pin and choose the target binary
from `remote-agent-linux-amd64`, `remote-agent-linux-arm64` or
`remote-agent-windows-amd64.exe`. Stop on any failed command.

```bash
version=0.1.5
repo=bhilton/remote-agent
binary=remote-agent-linux-arm64
wheel="remote_agent_client-$version-py3-none-any.whl"
gh release download "v$version" -R "$repo" -p "$binary" -p "$wheel"
gh release verify-asset "v$version" "$binary" -R "$repo"
gh release verify-asset "v$version" "$wheel" -R "$repo"
```

For Ubuntu, fetch the [service unit](../deploy/systemd/remote-agent.service)
and, for persistent storage, the [storage verifier](../deploy/systemd/verify-storage).
These are source files. Review them at the trusted release revision
separately from the attested assets.

```bash
for file in remote-agent.service verify-storage; do
  gh api -H 'Accept: application/vnd.github.raw+json' \
    "repos/$repo/contents/deploy/systemd/$file?ref=v$version" > "$file"
done
```

Transfer the wheel to the controller and the selected binary and deployment
files to a private staging directory on the target. Before installation,
compare the SHA-256 digests after transfer with the trusted originals.
Install the wheel in the framework's [Python environment](../python/README.md#install)
using the same version pin. No source checkout is required.

## Provision credentials and configuration

Use separate issuing authorities for agents and controllers. Keep signing
keys off both machines. Provision the following PEM files over a trusted
channel. The names match the examples below.

```mermaid
flowchart LR
    subgraph controller["Controller"]
        c["Python client"]
        ck["client.crt and client.key"] -->|identity| c
        at["agent-ca.crt"] -->|trust| c
    end
    subgraph target["Target"]
        a["Agent"]
        ak["agent.crt and agent.key"] -->|identity| a
        ct["client-ca.crt"] -->|trust| a
        a -->|runs as agent account| cmd["Commands"]
    end
    c <-->|mutual TLS| a
```

- The controller presents its client certificate and trusts the agent CA.
  Keep `client.key` on the controller.
- The target presents its agent certificate and trusts the client CA.
  Grant the agent account read access to `agent.key`. Commands under that
  account can read it too. Run only trusted workloads.
- Protect both unencrypted private keys from other users and protect
  trust bundles against modification. Check both clocks and the
  [certificate requirements](configuration.md#mutual-tls).
- Confirm target assignment independently and keep it stable for the job.
  Both supplied clients check the certificate chain without matching
  the hostname. A trusted agent on another machine could also answer.

Create `agent.json` beside the three target files. Replace the example IP
with a local IP reachable from the controller. Restrict network access
to the intended controllers. Use the state path for your deployment.

```json
{
  "listen": "192.0.2.10:8443",
  "state_dir": "/var/lib/remote-agent",
  "tls": {
    "certificate": "agent.crt",
    "private_key": "agent.key",
    "client_ca": "client-ca.crt"
  }
}
```

Check the spelling of `listen`. Omitting it or writing `Listen` can
bind the agent to every interface. Verify the actual listener after
startup. Keep the [state directory](configuration.md#what-the-agent-writes)
private on a local filesystem with working locks. Allocate a separate
writable workspace for tests.

## Ubuntu with local state

For a shared volume, skip to [persistent state](#ubuntu-with-persistent-state).
For local state, start in the target staging directory. Set `binary` to
the verified filename for this target.

```bash
binary=remote-agent-linux-arm64
sudo install -m 0755 "$binary" /usr/local/bin/remote-agent
sudo install -m 0644 remote-agent.service /etc/systemd/system/
```

Choose **one** account below, then [check and start the service](#check-and-start-the-ubuntu-service).

### Dedicated account

Create a system account with a private primary group. The configuration
and keys remain root-owned. The account needs read access to those
files, write access to state and permission to traverse parent directories.

```bash
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin remote-agent
sudo install -d -o root -g remote-agent -m 0750 /etc/remote-agent
sudo install -o root -g remote-agent -m 0640 agent.json agent.crt agent.key client-ca.crt /etc/remote-agent/
sudo install -d -o remote-agent -g remote-agent -m 0700 /var/lib/remote-agent
sudo install -d -m 0755 /etc/systemd/system/remote-agent.service.d
sudo tee /etc/systemd/system/remote-agent.service.d/account.conf >/dev/null <<'UNIT'
[Service]
User=remote-agent
Group=remote-agent
UNIT
```

### Root account

The shipped unit defaults to root. Use this path only if every trusted
controller and command may have root access.

```bash
sudo install -d -m 0700 /etc/remote-agent /var/lib/remote-agent
sudo install -m 0600 agent.json agent.crt agent.key client-ca.crt /etc/remote-agent/
```

## Ubuntu with persistent state

Use this path **instead of** the local installation. Both the normal
and rescue OS must boot without the cache disk. Each OS needs its own
unit, mount definition, verifier and drop-in. The shared volume holds
one executable and [independent histories](recovery.md#provision-the-two-environments).

### Guard the mount on each OS

Reserve a root-owned mount point such as `/srv/cache` for one local ext4
filesystem. Keep all agent paths on that volume free of symlinks,
stacked mounts and submounts. Restrict writes to trusted principals.
Record the assigned filesystem's lowercase UUID independently during
provisioning and store it outside the cache. Never derive the expected
identity from the active mount at startup.

Replace `<uuid>` throughout with that value. Add this entry to
`/etc/fstab`. For another mount point, use a simple absolute path
without spaces, change all paths and derive the unit name with
`systemd-escape --path --suffix=mount /srv/cache`.

```fstab
UUID=<uuid> /srv/cache ext4 defaults,nofail 0 2
```

Install the verifier outside the cache. It uses Linux procfs, util-linux
`findmnt`, `grep` and `awk`. Keep the service's tool search path independent
of the cache. **Do not write installation files until verification passes.**
An ordinary directory under a missing mount can look like a working
installation with empty history.

```bash
sudo install -D -m 0755 verify-storage /usr/local/libexec/remote-agent/verify-storage
sudo systemctl daemon-reload
sudo systemctl start srv-cache.mount
sudo /usr/local/libexec/remote-agent/verify-storage /srv/cache '<uuid>'
```

### Provision the shared volume once

In the staging directory prepare `normal/` and `recovery/`, each with its
own `agent.json` and three target TLS files. In both configurations set
`"state_dir": "state"`. Relative paths resolve beside each configuration.
Add `"boot_mode": "normal"` or `"boot_mode": "recovery"` respectively.
This declares the environment to the controller. It does not select a boot.

For a fresh volume, substitute the correct binary name below. On the
second OS, verify the mount and existing files, then skip to the
[service drop-in](#bind-the-service-to-the-mount-on-each-os).

```bash
binary=remote-agent-linux-arm64
sudo install -d -m 0755 /srv/cache/bin
sudo install -m 0755 "$binary" /srv/cache/bin/remote-agent
for mode in normal recovery; do
  sudo install -d -m 0700 "/srv/cache/$mode" "/srv/cache/$mode/state"
  sudo install -m 0600 "$mode/agent.json" "$mode/agent.crt" \
    "$mode/agent.key" "$mode/client-ca.crt" "/srv/cache/$mode/"
done
```

### Bind the service to the mount on each OS

Install the unit and create its drop-in **before enabling it**.

```bash
sudo install -m 0644 remote-agent.service /etc/systemd/system/
sudo install -d -m 0755 /etc/systemd/system/remote-agent.service.d
```

Save the following as root in
`/etc/systemd/system/remote-agent.service.d/storage.conf`.
On the rescue OS change the configuration path to
`/srv/cache/recovery/agent.json`. Restore the OS-local files and permissions
after reimaging.

```ini
[Unit]
Requires=srv-cache.mount
After=srv-cache.mount

[Service]
ExecCondition=/usr/local/libexec/remote-agent/verify-storage /srv/cache <uuid>
ExecStart=
ExecStart=/srv/cache/bin/remote-agent serve --config /srv/cache/normal/agent.json
```

`nofail` allows boot to continue. The service still requires the mount,
and the empty `ExecStart=` clears the local launch command.
The [guard](experiments/2026-12-storage-guard.md) checks mount identity
and flags at startup. It cannot authenticate a cloned disk, detect later
replacement or guarantee future writes. Keep the assignment and
[exclusive handoff checks](recovery.md#decide-what-can-run).

## Check and start the Ubuntu service

Inspect the effective unit before starting it.

```bash
sudo systemctl daemon-reload
systemctl show remote-agent.service -p User -p Group -p ExecStart \
  -p ExecCondition -p Delegate -p KillMode -p Restart -p RestartUSec
```

- Check the user, group, executable path and configuration path.
  An empty `Group` uses the account's primary group.
- Require `Delegate=yes` for command cgroups and `KillMode=process` for
  runner survival. Expect `Restart=on-failure` with a five-second delay.
- For persistent storage, check the verifier path and expected UUID in
  `ExecCondition` and run `systemctl is-active srv-cache.mount` separately.

If they match, enable startup at boot and start the service now. Adjust
the port below to match `listen`.

```bash
sudo systemctl enable --now remote-agent.service
systemctl is-active remote-agent.service
sudo ss -ltnp 'sport = :8443'
```

Expect `active` and a socket owned by the agent at the intended address.
The unit can become active before the listener opens. Allow time for
startup and check the socket again before proceeding.
A failed [start condition](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html#ExecCondition=)
can skip the service even when the start command succeeds. Check
`journalctl -b -u remote-agent.service` and, for persistent storage,
`journalctl -b -u srv-cache.mount`. Restore and verify the intended mount
before explicitly starting the service again. Ordering after
`network.target` does not guarantee the address is ready. A bind failure
or crash triggers the configured restart.

A deliberate stop leaves the service down. Runners and commands can
survive both stops and restarts. To end tracked work too, stop it through
the API first ([ADR 0040](adr/0040-unit-file-keeps-runners-alive.md)).
Continue with [controller verification](#verify-from-the-controller).

## Windows

Start in the intended logged-in session. Elevate only if the tests
require it. The published executable runs directly. A Windows launcher
service and safe-mode setup are [planned](plan.md#remaining-machine-and-launcher-work).

1. Create private directories for the program, configuration, state
   and workspace. Review inherited ACLs **before** placing keys there.
   Restrict modification of the program, configuration and trust bundle
   to trusted administrators. Give the launch account read and execute
   access to the binary, read access to configuration and TLS files and
   write access to its state and workspace.
2. Place the verified executable in `C:\RemoteAgent` and the configuration
   and target TLS files in `C:\RemoteAgent\config`. Use
   `"state_dir": "C:\\RemoteAgent\\state"` in JSON. Avoid `%` in the path
   because the command interpreter expands it in script paths. Omit
   `processes.containment` on Windows.
3. Start in the foreground from PowerShell. Keep the session open.

```powershell
& 'C:\RemoteAgent\remote-agent-windows-amd64.exe' serve --config 'C:\RemoteAgent\config\agent.json'
```

In another PowerShell window check the listening address and owning PID
with `Get-NetTCPConnection -State Listen -LocalPort 8443` for the example
port. Compare with the launched process. Check the agent log after the
first command for warnings about an enclosing Windows job object.
Terminating that job can also end runners that could not leave it.
[Hosted checks](installation.md#verify-a-release-in-actions) cover Windows
Server 2022. Windows 10 qualification remains open.

## Verify from the controller

Use the installed [Python client](../python/README.md#inspect-a-target)
from the controller's credential directory. Substitute the assigned
address and exact release pin. The [local trial](installation.md)
expects both roles on one machine and uses different credentials.

```python
from pathlib import Path

import remote_agent
from remote_agent import Client

pin = "0.1.5"
if remote_agent.__version__ != pin:
    raise RuntimeError("Unexpected client version")

with Client(
    "https://192.0.2.10:8443",
    ca=Path("agent-ca.crt"),
    cert=Path("client.crt"),
    key=Path("client.key"),
) as agent:
    info = agent.inspect()
    print(info)
    agent.require_version(info, pin)
```

Before submitting a command, compare the snapshot against the assignment.
Stop if required evidence is missing or unexpected. Remove temporary
staging copies of private keys once you have verified the installation.

| Check | Expected observation |
| --- | --- |
| Target | `os`, `arch`, `boot_mode` and `state_dir` match the provisioned environment. |
| Account | `user` and `elevated` match the intended launch account and privileges. |
| Serving process | `developer_mode` is false and `instance_id` is nonempty. |
| History | `request_index_complete` is true. |
| Containment | `process_containment` is `cgroup` on these Ubuntu services or `job_object` on Windows. |
| Admission | `process_containment_available` and `process_cleanup_ready` are both true. |

An instance ID identifies one agent lifetime. It cannot authenticate a
machine. Bind [new commands](../python/README.md#run-a-command) to the
inspected instance and inspect again after transitions. For a lost reply,
[preserve the original request](../python/README.md#recover-a-lost-response).
Readiness can change and does not establish that the machine is idle.
If blocked, check [containment](configuration.md#command-containment)
and [request recovery](configuration.md#incomplete-request-recovery).
