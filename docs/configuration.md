# Configuration

How the agent is started and what its configuration file holds. The decisions
behind this are in [ADR 0019](adr/0019-configuration.md); this document is the
reference for the settings that exist today. Later milestones add settings
together with the features that need them.

## Starting the agent
```
remote-agent serve --config <path> [--dev]
```

- `--config <path>` names the configuration file. There is no default
  location and no search path, so whatever starts the agent decides which
  configuration it uses.
- `--dev` turns on developer mode. Nothing in the file can turn it on, so a
  provisioned file cannot switch security off, and developer mode is visible
  in the agent's command line.
- Environment variables are not read. Every process the agent starts would
  inherit them.

Exit codes:

| Code | Meaning |
|---|---|
| 0 | The agent stopped because it was asked to, or only printed help. |
| 1 | The agent could not start, or stopped with an error. The reason is on stderr. |
| 2 | The command line was wrong. |

Outside developer mode the agent starts only when mutual TLS is completely
configured (SEC-8). It checks the files before creating state or listening.

The agent starts each runner with an internal command line.
```
remote-agent runner --process-dir <path> --containment <mechanism>
```
It is the runner of one tracked process
([ADR 0009](adr/0009-per-process-runner.md)). It reads the request from the
process directory, starts the command, waits for it and records the outcome
there. It also stops the command: at its deadline, and when the agent asks
it to. It reads no configuration file. It is not meant to be started by hand,
and its command line can change with any version. The agent starts runners
from the same binary file it runs from, so that file must stay in place while
the agent serves.

## The file
One JSON object in UTF-8. JSON has no comments, so the settings are explained
here instead.

```json
{
  "listen": "127.0.0.1:8443",
  "state_dir": "state",
  "tls": {
    "certificate": "agent.crt",
    "private_key": "agent.key",
    "client_ca": "client-ca.crt"
  },
  "log": {
    "level": "info"
  },
  "processes": {
    "max_age_seconds": 2592000
  },
  "connections": {
    "idle_timeout_seconds": 120
  }
}
```

A relative path is resolved against the directory that holds the file, not
against the working directory. With the file above at
`/mnt/agent/config/agent.json`, the state location is
`/mnt/agent/config/state`. The same volume can be mounted at a different path
in each environment that boots from it, and relative paths keep working in
all of them. An environment that needs different settings gets its own file.

### Settings

| Setting | Meaning | Default |
|---|---|---|
| `listen` | Address and port to serve on | `:8443`, every interface. In developer mode `127.0.0.1:8443`. |
| `state_dir` | The state location: the agent's log, the records and captured output of processes, and its other files ([ADR 0010](adr/0010-storage-layout.md)) | None; it is required. In developer mode, `remote-agent-dev` under the operating system's temporary directory. |
| `tls.certificate` | PEM file with the agent certificate first, then any intermediate certificates | Required outside developer mode |
| `tls.private_key` | PEM file with the matching unencrypted private key | Required outside developer mode |
| `tls.client_ca` | PEM file with one or more trusted client CA certificates | Required outside developer mode |
| `log.level` | The lowest level that is logged: `debug`, `info`, `warn` or `error` | `info` |
| `processes.containment` | Linux only. Select `cgroup` or `process_group` for new commands. See [command containment](#command-containment). | `cgroup` in normal mode, `process_group` with `--dev` |
| `processes.max_age_seconds` | Age at which the agent removes a finished process by itself. A whole number of seconds from 0 to 9223372036; 0 means never. | `2592000`, 30 days |
| `connections.idle_timeout_seconds` | Time after which the agent closes a connection that has no request in progress. A whole number of seconds from 1 to 86400. | `120` |
| `boot_mode` | States the boot mode that the agent reports: `normal`, `safe` or `recovery` | Detected: `safe` on Windows in safe mode, otherwise `normal` |
| `developer.allow_non_loopback` | Lets a developer mode agent listen on an address that other machines can reach | `false` |
| `developer.boot_id` | Replaces the boot identity that the agent reads from the operating system | None |

**`listen`** has the form `address:port`.
- The address is an IP address, or empty for every interface:
  `127.0.0.1:8443`, `[::1]:8443`, `:8443`.
- A host name is not accepted, `localhost` included. The loopback rule of
  developer mode must not depend on what a resolver answers.
- `0.0.0.0` means every interface, the same as an empty address. Where the
  system has IPv6, that includes IPv6.
- Port 0 lets the operating system choose a free port. The agent writes the
  port it got to `listen.json`, described below.

**`state_dir`** is created if it does not exist. The agent creates
directories and files there with access for its own account and group only,
where the file system has such permissions.
- Captured output is stored here until the process is removed, so the
  location needs room for the output of every process that is kept.
- Use a local file system with working file locks. If another agent owns
  the location or locking fails, the agent exits with code 1 and explains
  why on stderr before opening its log. Stop the previous agent before
  starting its replacement, even on another port. Runners use separate
  locks and can keep running ([ADR 0029](adr/0029-runner-lock-and-control-files.md),
  [ADR 0049](adr/0049-state-ownership.md)).
- On Windows a script is run by the command interpreter from a file under
  this location, and the interpreter reads `%` in a path as the start of a
  variable. Choose a path without `%`
  ([ADR 0026](adr/0026-script-files.md)).

**`log`** controls the minimum level. The agent keeps ten files and starts
a new one before a line would take a nonempty file over 10 MiB.
Lines are never split. See [ADR 0020](adr/0020-agent-log.md).

**`processes.max_age_seconds`** is the backstop for a client that does not
remove its processes (OPS-6, [ADR 0030](adr/0030-removing-processes.md)).
- A finished process is removed, with its records and its captured output,
  once the system clock is further past the time it finished than the limit.
  A process that has not finished is never removed. Expiry also skips
  processes awaiting confirmation of cgroup cleanup or release.
- The agent checks when it starts and then at intervals of a tenth of the
  limit, at least every second and at most every hour.
- The age is measured by the system clock. A clock that jumps forward makes
  the agent remove processes early. Where the clock cannot be trusted, set
  the limit to 0 and let the client remove what it has read.

**`connections.idle_timeout_seconds`** is about a connection between two
requests ([ADR 0042](adr/0042-connections-have-an-idle-limit-only.md)).
- A client that keeps connections for reuse should close an idle one sooner
  than the agent does, or be ready to send a request again.
- It does not limit a request in progress, however long that takes and
  whether or not bytes move: a transfer, a request that waits for a process,
  or a follow that has nothing to deliver. The agent has no limit for those.
- It cannot be turned off. The largest value is a day.

**`boot_mode`** is for an environment that the agent cannot recognize by
itself. A recovery environment has a configuration file of its own, and that
file says `"boot_mode": "recovery"`
([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)). The value is reported
by `GET /v1/agent` and changes nothing else.

The same response includes an opaque `instance_id` generated at startup.
It changes whenever the agent restarts, even on the same boot. Replacing
credentials while the agent runs leaves it unchanged. A controller can
detect a replacement by comparing two responses. For every new command,
send the inspected value as `expected_instance_id`. Keep the original
value on retries ([ADR 0053](adr/0053-serving-instance-identity.md)).

**`developer`** is allowed only together with `--dev`. A file that contains
it stops an agent that was started without `--dev`.

**`developer.boot_id`** makes a restart of the agent look like a restart of
the system for tests. When the value changes, the agent reports unfinished
processes with no runner as interrupted by a reboot. Recorded final
outcomes stand.
The value is any text that is not empty, and is reported as it is. A process
whose runner is alive is kept whatever the value says.

### Mistakes in the file
- An invalid value stops the agent from starting. The message on stderr names
  the setting, for example `log.level: "loud" must be one of "debug", "info",
  "warn" or "error"`. `null` is an invalid value for every setting.
- A setting the agent does not know is logged as a warning and otherwise
  ignored. A file written for a newer agent therefore still starts an older
  one, which the fallback after a failed update depends on. Names are matched
  exactly, including upper and lower case, so `Listen` is an unknown setting
  and not `listen`.
- A mistyped name is safe for security settings: they fail closed. A mistyped
  TLS setting leaves mutual TLS incomplete, and the agent refuses to start.
- A UTF-8 byte order mark at the start of the file is accepted.

## Mutual TLS

Provision separate issuing CAs for agents and clients. Every authenticated
client has full access. Install only client CAs in `tls.client_ca`. Give
controllers the agent CA file separately. Both CA files must contain only
complete PEM certificates for CAs, separated by optional whitespace. One
malformed entry invalidates the file. Each peer checks the other chain
against its own clock. Restore an incorrect clock independently if it
prevents reconnection. The handshake has ten seconds, separate from the
ten seconds for request headers.

The Go client's `client.TLSConfig` loads its certificate, key and agent CA
file once. Use a fresh configuration and transport after replacing them.
It verifies the chain without checking the host name because an agent can
change addresses. This authenticates membership in the fleet. Another
agent with a certificate from the same CA could answer in its place.

The agent reads all three files on every new connection. Replace each file
atomically where possible. A missing or malformed file or a mismatched
certificate and key prevents startup or fails that handshake. A new
connection can succeed as soon as the files are usable together.
To rotate client CAs, include both during the transition, then remove
the old CA. Existing connections keep their access. **To cut off clients
of a removed CA, restart the agent after replacing the file.**

## Developer mode
`remote-agent serve --dev` runs with no setup. In developer mode:
- authentication and encryption are off, and the agent says so in its log
  and in `GET /v1/agent`;
- the agent warns about a `tls` object and ignores its paths without opening files. JSON types are still checked.
- `--config` is optional, and `listen` and `state_dir` have the defaults
  shown above;
- the agent refuses a `listen` address that is not a loopback address, unless
  `developer.allow_non_loopback` is `true`;
- on a loopback address, the agent answers only a request whose `Host`
  header names a loopback address or `localhost`, with any port. A web page
  that points its own host name at the loopback address is refused that way
  ([ADR 0034](adr/0034-requests-from-a-browser.md));
- every log line also goes to stderr.

A developer mode file that listens on every interface:
```json
{
  "listen": ":8443",
  "state_dir": "state",
  "developer": {
    "allow_non_loopback": true
  }
}
```
Anyone who can reach that port can use the agent without credentials. The
agent then answers whatever the `Host` header names, because other machines
address it by names it does not know.

## What the agent writes

**Development state.** Use a fresh state location for process record
format 2. There is no migration from format 1. Finish outstanding work
and stop the old agent before switching. Preserve any evidence you need
and do not retry outstanding requests against an empty state location.
It has no record of what already ran.

In the state location:
```
agent/
  agent.lock         exclusive ownership until exit, leave the file in place
  listen.json        where this agent is serving
  log/               the agent's own log, JSON lines
cgroups/             Linux command groups awaiting release or reclamation
  <process ID>.json  ownership independent of the process history
processes/
  <process ID>.creating/   a request being prepared
  <process ID>/      one directory per accepted process
    request.json     what was asked for
    script.sh|.bat   the command text, when it was given as a script
    runner.lock      locked by the runner for as long as it lives; empty
    cgroup.pending   Linux cgroup awaiting cleanup or release
    cgroup.confirmed managed work verified gone
    cgroup.released  kept children intentionally released
    runner.ndjson    what happened: one JSON line each when the command started, when a stop began, when the rest was killed and when it ended
    runner.log       what the runner printed about its own problems; normally empty
    control/
      stop.json      the request to stop the process, when there was one
    verdict.json     the outcome, only when the runner could not record one
    stdout.log       captured stdout
    stderr.log       captured stderr
  <process ID>.removing/   a process that is being removed
```

`listen.json` is written once the agent accepts connections
([ADR 0022](adr/0022-acceptance-harness.md)):
```json
{"address": "127.0.0.1:50123", "pid": 4312, "started_at": "2026-12-07T10:15:00.123Z"}
```
The file stays when the agent stops. Its presence alone cannot establish
that an agent is running. When launching on port 0, read any existing
record before launch. Wait for a changed record with the expected PID,
then check that `GET /v1/agent` reports the same `started_at` as the file.
A PID or port can be reused, and the start time can move backwards.

Log files are named `agent-<sequence>.log`, for example `agent-000001.log`.
The number has at least six digits and continues across starts. Sort by
number because the clock can move backwards and the number can grow
beyond six digits
([ADR 0020](adr/0020-agent-log.md)). Each line is one JSON object with `time`
(RFC 3339, UTC), `level` (`DEBUG`, `INFO`, `WARN` or `ERROR`) and `msg`:
```json
{"time":"2026-12-07T10:15:00.124Z","level":"INFO","msg":"serving","address":"127.0.0.1:50123"}
```
The file naming and these three fields are part of the contract. The wording
of individual messages is not.

### Process directories
A process directory is named after the process ID that the API reports. The
agent and the runner are the only writers of the records, and the process
itself writes the two output files
([ADR 0005](adr/0005-processes-write-output-directly-to-files.md)).

- `stdout.log` and `stderr.log` hold the captured bytes and can be read
  on the machine while the process runs. Each exists only when
  that stream is captured in a file of its own: with `"stderr": "stdout"`
  both streams are in `stdout.log`, and a discarded stream has no file.
  The agent sets no size limit. Test authors should limit verbose output,
  rotate their own logs or discard streams they do not need. Provision
  `state_dir` for the output of running and retained processes. Age-based
  cleanup cannot stop a running command from filling the volume. A full
  volume can lose output without any indication in the process record
  and can prevent the runner from recording the outcome.
  If a lookup returns `disk_full` while saving an interruption, free
  space and look up the same process again. A missing start record
  cannot rule out execution. Keep the original request ID when retrying
  a submission while the request record is retained.
- The script file holds the text of the start request in UTF-8. On Windows
  its line ends are a carriage return and a line feed
  ([ADR 0026](adr/0026-script-files.md)).
- The agent prepares the request and any script under `<process ID>.creating`.
  It publishes them by renaming the directory to the process ID before
  launching a runner. Startup cleans up abandoned creations. A published
  directory missing its request is damaged and must be preserved.
- `runner_version` in `request.json` names the release selected at
  acceptance. The runner checks that it matches its build before starting
  the command. A missing or mismatched selection prevents execution and
  the runner reports `start_failed` if it can write the outcome. A different
  agent release can still inspect retained results after a restart.
- The stored request always has a `request_id` string. An empty string
  records an anonymous request. On the wire, omit the field for an
  anonymous start. A missing or ambiguous identity requires
  [repair and restart](#incomplete-request-recovery).
- `request.json`, `runner.ndjson`, `control/stop.json` and `verdict.json` are
  read through the API (`GET /v1/processes/{id}`). Their content is a
  contract between versions of the agent, not with other programs: read a
  process through the API.
- `runner.lock` has no content. The runner holds an operating system lock on
  it until it exits, and the lock, not the file, is what tells an agent that
  the runner is alive.
- A process is removed by renaming its directory to `<process ID>.removing`
  and removing that. Such a directory is no process. One that stays behind
  is left from a removal that was cut short, and the agent removes it when
  it starts or next checks the age limit.
- A file named like a record with `.tmp-<number>-<number>` appended is that
  record while it is being written: the process ID of the writer and a
  number of its own for each write. One that stays behind is left from an
  agent that died while writing it.

### Outside the state location
The agent writes outside the state location only what a client asks it to:
the files and directories of file requests, at the paths the client names.

While a file is uploaded, its content is in a file in the same directory
named `.<name>.upload-<random>`. The agent renames it to the path when the
upload is complete and removes it when the upload fails. One that stays
behind is left from an agent that was killed during the upload; nothing
removes it ([ADR 0032](adr/0032-file-access.md)).

Following files writes nothing. What a client has received is recorded in
the cursor that the client holds ([ADR 0033](adr/0033-following-files.md)).

## Headless Linux service

The [shipped unit](../deploy/systemd/remote-agent.service) runs the agent
and its commands as root. Every controller trusted by the client CA can
run arbitrary commands as root. Restrict access to that CA and the
controller keys. Use a dedicated test machine. Desktop tests need an
agent started inside the logged-in session.

Start with the JSON example above. Set `state_dir` to
`/var/lib/remote-agent` and choose a reachable listen address for a
remote controller. The example binds only to loopback. Provision the
server certificate for the address the controller will use. Keep the
certificate, private key and trusted client CA beside `agent.json`.
For [persistent state](#ubuntu-with-persistent-state), follow the
separate installation steps below before enabling the unit.
For a local installation, run these commands from the repository root
with the built Linux binary and credentials available.

```sh
sudo install -m 0755 remote-agent /usr/local/bin/remote-agent
sudo install -d -m 0700 /etc/remote-agent /var/lib/remote-agent
sudo install -m 0600 agent.json agent.crt agent.key client-ca.crt /etc/remote-agent/
sudo install -m 0644 deploy/systemd/remote-agent.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now remote-agent.service
sudo systemctl status remote-agent.service
```

Enabling starts the agent at boot under `multi-user.target`.
Ordering after `network.target` does not guarantee the configured
address is ready. A bind failure or crash triggers a restart after
five seconds. Check `journalctl -u remote-agent.service` for failures.

Keep `Delegate=yes` for both root and ordinary accounts. It lets the
runner create a private command cgroup. Verify the installed unit with
`systemctl show remote-agent.service -p Delegate -p KillMode` and check
[containment readiness](#command-containment) through the API.

Keep `KillMode=process`. It lets runners and commands survive agent
restarts and deliberate stops, even when systemd warns about leftover
processes. A stop leaves the agent down until started explicitly. To
end tracked commands too, stop them through the API before stopping the
service. See [ADR 0040](adr/0040-unit-file-keeps-runners-alive.md).

### Account and storage overrides

For a less privileged installation, create a dedicated account and group
and use `sudo systemctl edit remote-agent.service` before starting it.

```ini
[Service]
User=agent
Group=agent
```

Grant that account directory traversal, execute access to the binary,
read access to configuration and credentials, and write access to its
private state directory. For example, set the configuration directory
to root:agent mode 0750, its files to root:agent mode 0640, and the state
directory to agent:agent mode 0700. Keep the binary and unit root-owned.

### Ubuntu with persistent state

Use this profile on both the normal and rescue OS when the agent,
credentials and [independent state directories](recovery.md) live
on one local ext4 filesystem. The OS must be able to boot without
that disk. For local state, the standard installation above is enough
when history can be discarded.

Provision the service as root. **Install the drop-in before enabling
the unit.** A working copy under an unmounted directory or on a
different disk can appear ready with an empty history
([storage experiment](experiments/2026-12-storage-failures.md)).

1. Reserve a root-owned mount point such as `/srv/cache`. Keep the
   paths to the agent, configuration and state on that filesystem
   without symlinks, stacked mounts or submounts. Restrict writes to
   trusted principals. Verify the assigned volume independently at
   provisioning and record its lowercase filesystem UUID outside it.
2. Add the following entry to `/etc/fstab`. Replace `<uuid>` here and
   in the drop-in with the recorded value. Never learn the expected
   identity from the active mount during startup.

   ```fstab
   UUID=<uuid> /srv/cache ext4 defaults,nofail 0 2
   ```

3. Install the [verifier](../deploy/systemd/verify-storage) on each
   OS from the trusted release. Keep the verifier and the service's
   tool search path independent of the cache. The helper needs Linux
   procfs, util-linux `findmnt`, `grep` and `awk`.

   ```sh
   sudo install -D -m 0755 deploy/systemd/verify-storage /usr/local/libexec/remote-agent/verify-storage
   sudo systemctl daemon-reload
   sudo systemctl start srv-cache.mount
   sudo /usr/local/libexec/remote-agent/verify-storage /srv/cache '<uuid>'
   ```

4. Only after verification succeeds, provision the shared executable
   and separate configurations and state. Install the shipped unit
   and open the override for editing.

   ```sh
   sudo install -m 0644 deploy/systemd/remote-agent.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl edit remote-agent.service
   ```

   Add this override. Select the recovery configuration on the rescue OS.
   For another mount point, derive its unit name with
   `systemd-escape --path --suffix=mount /srv/cache` and update all
   paths. Use a simple absolute path without spaces.

   ```ini
   [Unit]
   Requires=srv-cache.mount
   After=srv-cache.mount

   [Service]
   ExecCondition=/usr/local/libexec/remote-agent/verify-storage /srv/cache <uuid>
   ExecStart=
   ExecStart=/srv/cache/bin/remote-agent serve --config /srv/cache/normal/agent.json
   ```

5. Run `sudo systemctl daemon-reload` and
   `sudo systemctl enable --now remote-agent.service`. Verify the
   service is active and inspect the authenticated agent before use.
   Restore the unit, verifier, expected UUID, drop-in, fstab entry
   and permissions when reimaging.

`nofail` allows OS startup to continue. The explicit mount dependency
still gates the agent. The empty `ExecStart=` clears the local command.
A failed condition can skip the service without failing the start
command. Inspect `systemctl status srv-cache.mount remote-agent.service`
and `journalctl -b -u srv-cache.mount -u remote-agent.service`.
Keep the machine out of service until the intended mount is restored.
Then start the mount and service explicitly or reboot and verify both.

The check verifies mount flags at startup. It cannot guarantee later
writes, detect disk replacement during execution or authenticate a
cloned disk. Keep independent assignment and exclusive handoff checks.

## Command containment

On Linux, use a delegated cgroup v2 subtree. Each command starts in its
own group. A child that changes process group or starts a session stays
within reach of stop, deadline and leftover cleanup. This assumes trusted
commands. A program with permission to move itself outside the subtree
can escape. See [ADR 0051](adr/0051-linux-command-containment.md).

Before execution the runner locks the process and records the command
group in `cgroups/<process ID>.json`. Keep this directory with the rest
of the state. A managed record binds the process to the boot, delegation
and particular group. A `cgroup.pending` marker in the process directory
protects its history if the ownership record goes missing. Never remove
these files to force a retry.

With `leftover_children: keep`, a recorded ordinary exit lets the agent
mark the group as released. You can then remove the process history
while a helper continues running. The agent checks for empty groups at
startup, after runner exit and once a minute even with expiry disabled
or a different containment setting. It leaves released children alone.

For a finished process with cgroup ownership, check `cleanup` separately
from the outcome. A wait can return `unconfirmed` while recovery is
underway. Read the process again to check progress. The agent renames
the pending marker to `cgroup.confirmed` when it verifies that managed
work is gone, or to `cgroup.released` when it releases kept children.
A `released` result persists even after those children exit. An absent
field gives no assurance about surviving work.

If deletion returns 409 `cleanup_unconfirmed`, keep the request ID and
inspect the agent and runner logs. Check state storage, permissions and
the original cgroup delegation. Retry deletion once the agent can verify
cleanup or release. A lost runner can leave live work behind even when
the command has a final outcome. The agent stops verified abandoned
groups automatically, even after restart. It records the recovery grace
deadline and forced termination in the managed ownership file so retries
do not restart grace. If the runner disappeared during graceful shutdown,
the agent can send SIGTERM again and allow one full recovery grace.
Uncertain ownership or damaged records can require operator repair.
The agent refuses new commands while abandoned work may remain.
A verified empty group permits work even during directory reclamation ([ADR 0052](adr/0052-linux-cgroup-recovery.md)).

For a developer launch with delegation, set
`"processes": {"containment": "cgroup"}` to exercise production behavior.
For Linux installations without delegation, explicitly selecting
`"process_group"` accepts weaker cleanup. This is also the developer
default on Linux. The agent warns because children leaving the group
can keep running after a reported stop or exit and escape the leftover
count. macOS uses process groups and Windows uses job objects. Omit the
setting on both platforms.

Before preparing a job workspace, call `GET /v1/agent` and verify the
pinned version, `request_index_complete: true`, the required
`process_containment` (`cgroup`, `process_group` or `job_object`),
`process_containment_available: true` and
`process_cleanup_ready: true`. Reject missing evidence or a
weaker selection. Existing runners keep their selection across restarts.

Cleanup readiness can change between requests. It checks for abandoned
Linux cgroup work even after a policy change. Healthy running commands
and intentionally released helpers are compatible with readiness.
Other platforms return true without claiming equivalent recovery.
If false or a new start returns 503 `cleanup_unconfirmed`, leave the
workspace intact. Check the agent log and affected processes. Allow
automatic recovery a bounded interval, then quarantine the machine
for inspection if still blocked. Preserve ownership and process records.
The refusal reserves no ID. Retained repeats and evidence retrieval
remain available. A successful check cannot prevent later runner loss.

At startup the Linux cgroup probe launches a short-lived internal helper
as the serving account and checks placement, signaling and cleanup.
If it fails, inspect the agent log and check delegation, the cgroup v2
mount and permissions. The agent never switches mechanisms on failure.
Diagnostics, files and management of existing commands remain available.
With a complete request index and matching instance, new starts return 503
`containment_unavailable` without reserving an ID. Repair the installation,
restart the agent and recheck readiness. Preserve the original request ID
and instance when recovering an uncertain submission. Only authorize new
work on the replacement after reconciling the earlier attempt.

Placement can still fail after acceptance. In that case the recorded
`start_failed` result keeps the request ID. A matching retry returns the
same process.

## Incomplete request recovery

For machines with a rescue OS, provision [independent normal and recovery
state](recovery.md) so a damaged normal index cannot block rescue commands.

If `GET /v1/agent` reports `request_index_complete: false`, the agent
cannot rule out repeating an earlier command. New starts and ambiguous
request IDs receive 503 `request_index_incomplete`. Unambiguous repeats,
diagnostics and management of readable processes remain available.
Expiry skips affected directories and process deletion returns
409 `process_record_unresolved` for them.

1. Pause submissions. Check the agent log for affected process IDs and
   causes. Inspect surviving processes and reconcile command effects
   with the controller. A refusal says nothing about an earlier attempt.
2. Preserve the affected state. Stop the agent before repairing records.
   Runners can outlive it, so account for them before changing files.
3. Resolve read failures or restore records from a trustworthy copy.
   If records disagree, investigate every claimant. Deleting evidence
   or inventing an ID can cause duplicate execution. If recovery is
   impossible, reconcile the work before deciding whether to discard state.
4. Restart even if the read failure was temporary. Verify that
   `request_index_complete` is true. Before resuming submissions, check
   that the intended target still retains the relevant records. Removal,
   expiry and lost state can all release IDs.
