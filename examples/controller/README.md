# Inspect the agent, run a command or transfer a file

Run the example from this directory in the repository's uv workspace
with Python 3.14 or later. It uses the matching [Python client](../../python/README.md)
for inspection, command submission and observation, captured output,
application logs, file transfers and HTTPS setup. The example owns
recovery, evidence storage and publication. For direct integration, see
[Python evidence recipes](../../python/README.md#choose-an-evidence-collection-method).
The client makes one attempt per call. The retry schedules, exit codes
and local files below belong to this CLI.

Substitute the assigned HTTPS origin and absolute paths to the agent CA
bundle, client certificate and matching unencrypted key. Keep credentials
and local results in private directories outside the checkout.

Every authenticated client has full access. The controller verifies the
agent certificate chain and validity against the supplied CAs. Because
addresses change, any agent issued a certificate by those CAs can answer.
Use this example only where orchestration keeps the address assigned to
the intended target throughout the operation, including retries. Confirm
the assignment again before resuming a download. The example cannot
detect reassignment. File operations could affect another machine, and
collected evidence could mix data from different machines.

## Inspect the agent

In a POSIX shell, set `keys` to the absolute path of the controller
credential directory and `work` to a private local working directory.
Use that shell throughout. The `${keys:?}` and `${work:?}` checks stop
the command if a required path is empty or unset.

```sh
uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca "${keys:?}/agent-ca.crt" --cert "${keys:?}/client.crt" --key "${keys:?}/client.key" --inspect
```

This action makes one `GET /v1/agent` without redirects or retries. It prints
the full JSON object, including fields added by newer agents, and exits
0 even when readiness is false. The client validates version, OS,
architecture and any other known fields present. The CLI also requires
a nonempty string `instance_id`. A failed request, unexpected status or
invalid description gives exit 2 with a diagnostic on stderr and empty
stdout. The library alone can identify a release without an instance ID.

Check the intended environment, including `boot_mode`, before recording
`instance_id`. Compare this opaque string for exact equality to detect a
restart even on the same boot. It cannot establish machine identity.
Both command modes require a nonempty `--expected-instance-id`. The
controller sends it unchanged on every submission attempt and never
refreshes it automatically. Inspection and file transfers reject this option.

Before preparing a production workspace, have the orchestrator inspect
the agent. Require the pinned `version`, `request_index_complete: true`,
the expected `process_containment` (for example, `cgroup` on Linux),
`process_containment_available: true` and
`process_cleanup_ready: true`. Reject missing fields. The example
leaves this check to the orchestrator. Do not gate recovery of an earlier
submission on current readiness. It describes new launches only.

## Run a command

Set `INSTANCE_ID` to the exact `instance_id` from the verified inspection.
After `--`, supply the executable and arguments for the target machine.
Replace `/usr/bin/hostname` with an available program on that target.

```sh
uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca "${keys:?}/agent-ca.crt" --cert "${keys:?}/client.crt" --key "${keys:?}/client.key" \
  --expected-instance-id="$INSTANCE_ID" \
  --results "${work:?}/results" -- /usr/bin/hostname
```

Choose a new results directory for each run. The controller refuses even
an empty existing directory before starting the command. It writes the
available captured bytes to `stdout` and `stderr` there. Capture is best
effort. An unsuccessful download leaves partial evidence in place.

For a finished command, standard output contains one JSON object with
`request_id`, `id` (agent process ID), `outcome`, and, when reported,
`exit_code`, `detail` and `interrupt_reason`. Read the remote exit code
from JSON because a local exit status cannot represent every Windows code.
Both modes include `stdout_complete` and `stderr_complete` whenever the
outcome is known. These describe retrieval of available bytes. A false
flag means status 2 unless cancelled.

Both modes include `cleanup` when the agent reports it for a finished
Linux cgroup command. A verified output lookup can refresh this field.
`confirmed` means managed work is gone. `released` means the agent
intentionally left children running, even if they have since exited.
`unconfirmed` or an absent field gives no assurance that work is gone.
The controller does not wait for cleanup or use it to decide exit status.

Default mode requests the first 64 KiB of each stream on submission.
If the command is still running, subsequent waits omit output. Once a
wait reports completion, the controller records the outcome and requests
both prefixes together. It saves both before reading the rest sequentially
so a stalled download leaves diagnostics from the other stream. If the
combined lookup returns HTTP 500 with code `internal`, the controller
checks the process identity and result again before reading each stream
separately from byte zero. A failed stream leaves the other eligible for
collection while storage works. Unlimited retries can delay that second
stream. An invalid output observation leaves that stream incomplete.
Malformed response headers prevent saving bytes from that response.
Earlier bytes remain available. A valid response that ends before a
previously observed size can still add partial evidence, but collection
of that stream ends as incomplete.

| Local exit | Meaning |
| --- | --- |
| 0 | The command exited with code zero. |
| 1 | The command exited unsuccessfully or another outcome was reported. |
| 2 | The controller failed. Check standard error before using any files. |
| 130 | Ctrl+C ended the local operation. |

A wait can repeat indefinitely. Ctrl+C and communication failures leave
the remote command alone. Ctrl+C exits with status 130 and prints a
summary only if the outcome is already known. Unconfirmed streams are
marked incomplete. Submission diagnostics on standard error include
`request_id`, `expected_instance_id` and the process ID when known.
After a transient submission failure,
the controller retries with the same request ID and body for up to
300 seconds by default. Set `--submission-recovery-timeout` to a positive,
finite number of seconds. The interval starts at the first failure and
limits when retries begin. An outstanding reply can still identify the
process after expiry. The controller reports `submission recovered` only
after validating the request ID, process ID and state.

- `Submission refused` means the agent rejected the first attempt before
  launching the command.
- `Submission outcome unknown` means the command may have started.
  This includes a refusal after a lost reply, an invalid response and
  cancellation during submission. Reconcile the original request before
  authorizing new work. Without a result, standard output stays empty.

Retain process records through recovery. If a record expires or is removed
while the original instance is serving, a retry can run the command again.
Running the controller again creates a fresh request.

A retained request can resolve after an agent restart. A refusal such as
409 `agent_instance_changed` stops submission retries. For a lost reply,
[observe the original work](../../python/README.md#recover-a-lost-response)
before authorizing another command. Preserve the original request and both
IDs outside the example. The CLI avoids an automatic scan because it may
require reading every retained record. For blocked starts or cleanup, see
[agent troubleshooting](../../docs/operations.md#find-a-problem-by-symptom).

Once the process ID is known, the controller only reads
that process. A restart of the agent interrupts connections while a
surviving runner continues. After a reboot, an `interrupted` outcome
is final. The controller never reruns that process.

In both modes `--recovery-timeout` bounds each continuous read outage
independently. Zero (the default) allows unlimited recovery. After a
transient disconnect the controller checks the process without waiting
before resuming long waits. Default output reads resume at the number
of bytes saved.

## Live output and logs

Add `--live` before `--` to read the binary `stdout` and `stderr` files
while the command runs. The controller reserves its own standard output
for the final JSON object. Each `--log` adds an absolute remote path or
pattern and implies live mode. Quote patterns to prevent local expansion.

```sh
uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca "${keys:?}/agent-ca.crt" --cert "${keys:?}/client.crt" --key "${keys:?}/client.key" \
  --expected-instance-id="$INSTANCE_ID" \
  --results "${work:?}/run-01" --log '/var/log/app.log*' -- /opt/tests/run
```

The agent must accept the log request before the controller submits the
command. Acceptance can precede the first scan. The CLI starts with
existing content and includes files that appear later.
Match rotated names if a file might change names between polls or while
disconnected. Files that appear and disappear between polls can go unseen.

Read `logs/events.jsonl` in order. Each `segment` record maps a numbered
binary file such as `logs/000001` to a remote `path` and starting byte
`offset`. The `file` number belongs to one `response`. A rename keeps
the segment. A resume or truncation starts another, created when the
first bytes are committed. Quiet discoveries leave only journal entries.
Do not concatenate segments based solely on matching names and offsets.

Only the controller's main thread writes evidence. It advances the
in-memory cursor after writing the entire batch and closing its files.
A local write failure leaves partial evidence in place and ends that
collection to avoid duplicating bytes on replay. The cursor survives
a reconnect during this invocation only. For recovery across worker loss,
[save each batch with its cursor](../../python/README.md#follow-application-logs-continuously)
in the framework.

When the command finishes, the controller cancels live log following and
drains remaining logs from the last saved cursor, or from the beginning
if none was saved. It ignores late messages from the old reader, even if
that reader is still connecting. A short-lived file or warning in a
discarded batch may no longer be visible during the drain.

When logs were requested the summary also includes `logs_complete`.
False means status 2 unless cancelled, even if the command succeeded. Read the remote outcome from the summary when available.
A log truncation, loss or read error
can indicate missing data, so it sets `logs_complete` to false even if
later reads succeed. A failed stream leaves other streams running while
process monitoring and results storage remain usable.

### Timeouts and recovery

All values are in seconds. Allow extra time for scheduling on simulated
targets. For example, use `--heartbeat-seconds 30 --stream-timeout 90`
to tolerate a slower agent.

| Option | Default | Purpose |
|---|---:|---|
| `--heartbeat-seconds` | 5 | Request a heartbeat after 1 to 300 whole seconds of silence. |
| `--stream-timeout` | 15 | Reconnect after this much inactivity. Must exceed the heartbeat interval and stay within Python's platform limit (`threading.TIMEOUT_MAX`). |
| `--connect-timeout` | 15 | Limit connection establishment. |
| `--read-timeout` | 90 | Limit ordinary read inactivity. Must exceed the 60-second process wait. |
| `--submission-recovery-timeout` | 300 | Bound the time to start submission retries in either command mode. |
| `--recovery-timeout` | 0 | Bound each continuous read outage independently. Zero allows unlimited recovery. |
| `--log-drain-timeout` | 30 | Limit final log collection after learning the process finished, even while data arrives. |

Commands retry transient network failures immediately, then with
randomized delays up to 30 seconds. Live output resumes after the last
complete frame kept. Logs resume from the last committed cursor.
A complete output frame, heartbeat or committed batch, even an empty one,
resets that stream's recovery timer. Opening a stream or switching to the
final drain leaves an existing outage deadline in force. A rejected HTTP
request, TLS alert or malformed response ends the affected operation.
For unattended runs consider a finite recovery timeout long enough to
receive a heartbeat. A peer can reset the connection without sending a
TLS alert, which looks like a transient outage.

## Standalone file transfers

Run one transfer per invocation. Supply the remote path in the agent's
native absolute syntax. Both parent directories must exist.

```sh
uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca "${keys:?}/agent-ca.crt" --cert "${keys:?}/client.crt" --key "${keys:?}/client.key" \
  --upload "${work:?}/local.cfg" /tmp/test.cfg

uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca "${keys:?}/agent-ca.crt" --cert "${keys:?}/client.crt" --key "${keys:?}/client.key" \
  --download /tmp/crash.dmp "${work:?}/crash.dmp"
```

An upload creates or replaces a regular file. Keep the source stable
and reserve the destination for this upload. The agent may already have
replaced the file if reading the resulting metadata fails or the reply
is lost. A retry sends the whole upload again
after checking local metadata. The controller checks the size and SHA-256
returned by the agent against the bytes sent.

Wait for the producer to finish writing a dump and keep it unchanged
through download, resume and verification. A rewrite can change unread
bytes even during a single request.

A download reserves `crash.dmp.part` and `crash.dmp.part.json` beside
the requested destination. Use one writer in a trusted directory on a
filesystem supporting hard links. Publication creates a link after
metadata verification by default. An existing destination is never
overwritten. Success removes both working names. If local cleanup fails
after publication, the destination and working names can coexist. Check
all three before retrying. An interrupted transfer leaves partial
evidence. Add `--resume` to the download command to continue from the
length of the partial file. Keep both files together and unmodified.

The sidecar records version 1, agent origin, remote path, size,
modification timestamp and verification level. Use the same origin and
exact remote path spelling on resume. The agent can return a cleaned path,
but the sidecar keeps the spelling you supplied.
A reboot alone does not invalidate a partial. The controller checks size
and modification time before resuming and at completion. Identical
metadata can conceal replacements, and these checks cannot detect
local corruption.

Add `--verify-sha256` for a digest comparison. This costs a full extra
read on the target after retrieval. Resume hashes the local prefix too.
Once requested, verification remains mandatory on subsequent resumes.
The checksum request sends no progress. Increasing `--checksum-timeout`
cannot prevent an intermediary from closing an idle connection.
If the checksum is unavailable, retry with `--resume` to verify the complete
partial without downloading again. A confirmed metadata or digest mismatch
marks the sidecar with `mismatch` and prevents further resume. Choose
a new destination or deliberately remove both working files to start over.

### Transfer timeouts and reporting

There is no overall deadline. Adjust these intervals in seconds for slow
targets and intermediaries that close idle connections. Connection,
read and checksum timeouts must be positive and at most
`threading.TIMEOUT_MAX` seconds.

| Option | Default | Purpose |
|---|---:|---|
| `--connect-timeout` | 15 | Bound connection setup and each upload socket write. |
| `--read-timeout` | 90 | Bound ordinary read inactivity. |
| `--checksum-timeout` | 300 | Wait for the remote digest. The request stays silent during hashing and is attempted once. |
| `--recovery-timeout` | 0 | Limit each continuous outage. Zero allows unlimited recovery. |

Transient failures use the live retry schedule. Download retries resume
from the bytes written. Additional downloaded bytes or a successful upload
reset the recovery budget. A blocked network call can exceed the budget.
A TLS rejection, HTTP error, invalid reply or local storage failure ends
the operation.

Success exits 0 and writes one JSON object containing `operation`, remote
`path`, `size` in bytes and `verification` (`metadata` or `sha256`). Digest
verification includes `sha256`. Downloads include `resumed_from`, the
initial prefix length or zero. Diagnostics go to stderr. Failure exits
2 and Ctrl+C exits 130, both without a success summary.

## Development

Run `uv sync --locked`, then use the following commands from this directory.

```sh
uv run --locked ruff format --check .
uv run --locked ruff check .
uv run --locked mypy .
uv run --locked pytest
```

For integration, return to the repository root and follow the
[installed-wheel checks](../../python/README.md#run-checks). Confirm the
`controller` subtest passes with the same installed wheel as the client
consumer. Set `UV_PYTHON` to select the interpreter for all steps.

On Linux and macOS, run [`make all` from the repository root](../../README.md#development)
for the full development checks, or `make integration` for the installed
wheel exercise alone.
