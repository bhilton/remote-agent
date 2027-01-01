# Deploy and operate Remote Agent

[Deploy on a dedicated test machine](#choose-a-deployment) ·
[Maintain the agent](#maintain-the-agent) ·
[Troubleshoot a failure](#troubleshoot-the-agent)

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
version=0.1.39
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
flowchart TB
    subgraph controller["Controller"]
        c["Python client<br/>client.crt<br/>client.key"]
        at["agent-ca.crt"] -->|trust| c
    end
    subgraph target["Target"]
        a["Agent<br/>agent.crt<br/>agent.key"]
        ct["client-ca.crt"] -->|trust| a
    end
    c <-->|mutual TLS| a
    a -->|runs as agent account| cmd["Commands"]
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

For unattended work, keep the unit under the system manager even when
it runs as a dedicated user. A [user-manager trial](experiments/2027-01-user-service.md)
lost the runner after the last login ended. The next login could read
history but could not verify cleanup. If that happens, follow
[unconfirmed cleanup](#unconfirmed-cleanup).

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
   Use an absolute drive-letter working directory if Windows scripts
   will inherit it. Otherwise supply one in each script request's `cwd`.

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

On the controller, use the interpreter where you
[installed the verified wheel](../python/README.md#install). Save its
absolute path before switching to the directory containing `agent-ca.crt`,
`client.crt` and `client.key`. Run the script below from that directory
with the same interpreter. Substitute the assigned address and the version
used to download the wheel, without the tag's `v`. The [local trial](installation.md)
expects both roles on one machine and uses different credentials.

```python
from pathlib import Path

import remote_agent
from remote_agent import Client

pin = "0.1.39"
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

Before preparing each job's workspace, inspect the agent and compare
the snapshot against the assignment. Stop if required evidence is
missing or unexpected. Remove temporary staging copies of private keys
once you have verified the installation.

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
If blocked, [troubleshoot the agent](#troubleshoot-the-agent).

## Maintain the agent

### Renew credentials

For a new certificate under the same issuer, keep the trust bundles in
place. Stage and validate the matching certificate and key privately.
Preserve the [file permissions](#provision-credentials-and-configuration)
and replace each file atomically where possible. Schedule a quiet interval
if the key changes. The two files change separately, and a mismatched
pair can temporarily prevent startup or new connections.

- **Target** — Replace `agent.crt` and its key `agent.key`. The agent reads
  its files at each handshake. No restart is needed for renewal.
- **Controller** — Replace `client.crt` and its key `client.key`. After any
  controller credential or trust change, create a new Python `Client` or
  rebuild both the Go TLS configuration and HTTP transport. An existing
  client can open a new connection with credentials it loaded earlier.

[Inspect the assigned target](#verify-from-the-controller) over a fresh
connection. For a renewed agent certificate, use a separate TLS inspection
tool to compare the presented certificate with the replacement. The
Python `inspect()` result has no certificate details. Expect the same
`instance_id` during live renewal. Remove temporary key copies after verification.

### Change an issuing CA

1. Add the new CA alongside the old one **where the peer is verified**.
   For a new controller issuer, update `client-ca.crt` on each target.
   For a new agent issuer, update `agent-ca.crt` on each controller.
   Include both `normal/` and `recovery/` deployments on persistent
   storage, even when one is offline.
2. Renew the affected identities as above. Test each environment on
   its assigned boot. While both issuers are trusted, a successful
   inspection alone cannot prove the agent switched certificates.
   If the agent issuer changed, test with a fresh client trusting only
   the new agent CA.
3. Once every affected peer has migrated, remove the old CA from the
   bundles. Close old controller clients, rebuild them and verify the
   new connections. To cut off existing sessions after removing a
   controller issuer, follow the steps below.

### Withdraw access

The agent cannot revoke an individual certificate while it still trusts
its issuer. Identify all controllers that share that trust and arrange
replacement access first. Remove every chain of trust for the retired
issuer from the agent's client CA bundle.

**Existing connections retain access.** Restart the agent to close them
(`sudo systemctl restart remote-agent.service` on Ubuntu, or stop and
relaunch the [foreground process](#windows) on Windows). Verify a new
instance with authorized credentials. When safe, confirm the old credentials
fail TLS authentication on a fresh connection. A timeout is inconclusive.
Account for surviving commands and reconcile lost replies.

If you suspect compromise, isolate the machine immediately. An authenticated
client can change files and launch commands with the agent's privileges.
Use a trusted environment to assess the installation, credentials and
persistent storage before reuse. Reimaging only the test OS can leave
modified files on the cache volume.

### Manage storage and retention

Budget for peak concurrent output and retained jobs. Check the state
volume and workspace separately. Inside the [Python client](../python/README.md#inspect-a-target)
context, substitute the target's actual directories.

```python
for path in ("/var/lib/remote-agent", "/var/tmp/work"):
    print(path, agent.files.space(path).available_bytes)
```

The result is a snapshot for the serving account. It reserves no space.
Check filesystem quotas and, on Linux, free inodes as well.

| Data | What limits it | Operator action |
| --- | --- | --- |
| Agent diagnostics | Rotation targets ten files of 10 MiB each. Oversize lines or failed cleanup can exceed this. | Collect logs before repeated restarts. Each start opens a new log. |
| Process records and captured output | Output has no size limit. Finished history normally expires after 30 days. | Limit verbose output at the source and archive results off-target. |
| Workspace files and application logs | Process expiry leaves them in place. | Arrange separate rotation and cleanup. |

For verbose commands, [isolate bulk output](experiments/2026-12-capture-storage.md)
on storage that cannot consume the free blocks or inodes needed by state.
Verify the intended mount before launch. A different path on the same
filesystem shares capacity. Budget for concurrent writers and retained
history together. Two successful space checks can count the same free bytes.

- Direct both tool streams to workload-owned files if the tool can be
  verbose. Include descendants. Keep any captured diagnostics small
  at the source, including error paths.
- Both streams default to files in state. If the workload supplies all
  diagnostics elsewhere, set `capture` to
  `{"stdout":"discard","stderr":"discard"}` in the original start
  request. Discarded bytes cannot be recovered. Preserve a way to
  diagnose failures before the workload opens its own log.
- Validate required evidence separately. A tool can ignore a write
  failure and exit zero. A full bulk volume can also prevent writing
  the final workload result.

[Age-based expiry](configuration.md#settings) runs at startup and periodically.
It cannot protect against a running command filling the disk. Setting
`processes.max_age_seconds` to zero leaves removal to the controller.

After reconciling the outcome and saving evidence, remove finished
processes through `DELETE /v1/processes/{id}`. Never delete records by
hand to reclaim space. Removal or expiry frees the request ID even if
a `.removing` directory still occupies space. Replaying the request
on the same agent instance can then **run the command again**.

On Linux a kept helper can continue filling a deleted capture file
through an inherited descriptor. Account for those writers before
relying on reclaimed space. Verify available capacity after they close
the files. Process cleanup readiness alone cannot establish capacity.

## Troubleshoot the agent

### Before you repair or retry

1. Pause submissions. Keep the assignment, original request body,
   `request_id`, `expected_instance_id` and any process ID off-target.
   Confirm the machine, boot environment and backing volume independently.
2. Save the [agent logs, runner logs and captured output](configuration.md#what-the-agent-writes)
   and application evidence before restart, deletion or clock correction.
   A forward clock jump can expire history early. Protect originals,
   omit private keys and redact sensitive content from copies you share.
3. Look up a known process ID on the original environment. If you have
   only a request ID, follow every process page through the last one
   without `next`, even across empty pages. A match alone cannot verify
   the original request body. A miss or later refusal cannot rule out
   earlier execution.
4. **Account for starts still in flight.** A command can first reach the
   agent after the controller returns, even if a full scan found no match
   and the agent reported `process_cleanup_ready: true`. Before assigning
   conflicting work, prevent further submissions by the old controller,
   account for requests already sent and reconcile accepted work and its
   effects.

   On a persistent target, a verified replacement agent rejects new starts
   bound to the previous instance ([ADR 0053](adr/0053-serving-instance-identity.md)).
   Already accepted work can continue across replacement. Check retained records
   and device health separately. For a disposable environment, verify
   reclamation with its owner before reassigning shared resources.

For a [lost reply](../python/README.md#recover-a-lost-response), preserve
the original request and instance on replay. Never substitute a fresh
instance or request ID to get past a refusal. If the request was anonymous
or retention is uncertain, reconcile its effects before authorizing any
new execution. After repair, repeat [controller verification](#verify-from-the-controller)
before preparing a workspace.

### Find a problem by symptom

| Observation | First action |
| --- | --- |
| Agent unavailable or TLS fails | [Check startup and connectivity](#startup-and-connectivity). |
| History unexpectedly empty despite readiness | [Check the state volume](#unexpectedly-empty-history) before changing mounts. |
| Start returns 409 `agent_instance_changed` | Reinspect the target and [reconcile the earlier attempt](#before-you-repair-or-retry). |
| Start returns 409 `request_id_reused` | Compare the conflicting request with the controller's original. Investigate who submitted it. |
| Start returns 503 `request_index_incomplete` or deletion returns 409 `process_record_unresolved` | [Preserve and repair the affected records](#incomplete-request-recovery). |
| Start returns 503 `containment_unavailable` | [Check Linux delegation](#containment-unavailable). This attempt reserved no ID. |
| Start returns 503 `cleanup_unconfirmed` | [Protect the workspace](#unconfirmed-cleanup). This attempt reserved no ID. |
| Deletion returns 409 `cleanup_unconfirmed` | [Check cleanup](#unconfirmed-cleanup). The process and request ID remain reserved. |
| Request returns 500 `disk_full` | [Restore capacity](#full-disk). The command may already have run. |

### Startup and connectivity

Check [Ubuntu service status and the journal](#check-and-start-the-ubuntu-service)
or [Windows console errors and the listener](#windows) first. Verify the
configuration path, account permissions, state lock owner and listening
address. Leave `agent.lock` in place. If the agent is running, check its
latest log in `state_dir/agent/log/` by numeric sequence.

For TLS failures, check both clocks, certificate validity, matching keys,
read permissions and [complete CA bundles](configuration.md#mutual-tls)
in each direction. Restore an incorrect clock independently. Correct the
files and [retest with a new client](#renew-credentials). A working pooled
connection can hide a broken replacement.

### Unexpectedly empty history

Check the assignment, boot mode and configured state directory. An
ordinary directory at the expected mount path can look healthy. For
the persistent Ubuntu deployment, run only the installed verifier
with the UUID recorded independently during provisioning.

```bash
sudo /usr/local/libexec/remote-agent/verify-storage /srv/cache '<uuid>'
```

If verification fails, stop the service and account for surviving runners
before changing mounts. Mounting over live state can hide records. Preserve
both histories separately. Verify the intended volume before starting the
service again. Even if the check passes, keep submissions paused until
you can explain the missing history and reconcile outstanding work.

### Incomplete request recovery

When `request_index_complete` is false, the agent refuses new starts
and ambiguous request IDs. Unambiguous repeats, diagnostics and management
of readable processes remain available. Affected directories are protected
from expiry and removal.

1. Identify affected process IDs in the agent log. Check every claimant
   if IDs conflict. Preserve the state and reconcile command effects.
2. Stop the agent before repair. Account for surviving runners before
   changing files. Resolve read failures or restore records from a
   trustworthy copy. Never invent an ID or discard a conflicting record
   to make the index complete.
3. Restart even after a temporary read failure. Verify
   `request_index_complete: true` and confirm the expected records are
   still present. If you cannot establish what ran, [escalate to rescue](#when-to-switch-to-rescue).

### Containment unavailable

If `process_containment_available` is false, check the startup probe
error in the agent log, the cgroup v2 mount, service account permissions
and [effective delegation](#check-and-start-the-ubuntu-service). Repair
the installation and restart. Keep the required containment mechanism.
Diagnostics, file access and management of existing commands remain
available during the refusal.

Placement can also fail **after acceptance**. A recorded `start_failed`
retains the request ID. A matching repeat returns that process.

### Unconfirmed cleanup

When `process_cleanup_ready` is false, leave the workspace intact.
Read the affected processes and inspect agent and runner logs. Check
storage, permissions and the original cgroup delegation. Preserve the
[ownership records](configuration.md#command-containment). Allow a bounded
interval for automatic recovery, then quarantine the machine if still
blocked. Retained repeats and evidence retrieval remain available.

Check each process's `cleanup` separately from its outcome. A finished
command can have unconfirmed cleanup even after a wait. Read it again
before retrying a blocked deletion. Wait for confirmation or release.
A `released` helper may still be running, and an absent field gives no
assurance. Neither readiness nor successful deletion proves exclusive use.

### Full disk

[Check capacity](#manage-storage-and-retention) on the state volume and
the affected workspace or upload destination. Free unrelated expendable
space first. Lookup, listing and wait can all fail if the agent cannot
record an interruption. Read the same process again after freeing space.
A missing start record cannot rule out execution, and even a recorded exit
can accompany [lost output](experiments/2026-12-ubuntu-full-state.md#measurement).
Record any gaps in the evidence.

On Linux with cgroup containment, [a full state volume](experiments/2026-12-cgroup-full-state.md)
can also block forced cleanup after runner loss. The original deadline
cannot protect the device once the runner is gone. Even after lookup
returns `interrupted`, check `cleanup` and
[admission readiness](#unconfirmed-cleanup) again. Restore both free
blocks and inodes. Leave the agent's records intact so it can retry.
Verify any intentionally released helpers and device health separately.

### When to switch to rescue

If local repair is unsafe or the state cannot be trusted, mark the
machine dirty and keep it out of the pool. Before allowing rescue work,
establish that the previous OS or its agent and work have stopped.
Follow the [rescue decision diagram](recovery.md#decide-what-can-run).
The rescue agent's independent history cannot settle a normal submission.
Reimaging can leave the damaged normal state intact.
