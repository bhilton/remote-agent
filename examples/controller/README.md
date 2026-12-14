# Run a command on an agent

From this directory, use uv with Python 3.14 or later. Supply the HTTPS
origin, the issuing agent CA bundle, and a client certificate and matching
unencrypted private key. Use an argument list after `--`. The executable
and arguments refer to the target machine.

```sh
uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca agent-ca.pem --cert client.pem --key client-key.pem \
  --results results -- /usr/bin/hostname
```

Every authenticated client has full access. The controller verifies the
agent certificate chain and validity against the supplied CAs. Because
addresses change, any agent issued a certificate by those CAs can answer.

Choose a new results directory for each run. The controller refuses even
an empty existing directory before starting the command. It writes the
available captured bytes to `stdout` and `stderr` there. Capture is best
effort. An unsuccessful download leaves partial evidence in place.

For a finished command, standard output contains one JSON object with
`request_id`, `id` (agent process ID), `outcome`, and, when reported,
`exit_code`, `detail` and `interrupt_reason`. Read the remote exit code
from JSON because a local exit status cannot represent every Windows code.

| Local exit | Meaning |
| --- | --- |
| 0 | The command exited with code zero. |
| 1 | The command exited unsuccessfully or another outcome was reported. |
| 2 | The controller failed. Check standard error before using any files. |
| 130 | Ctrl+C ended the local operation. |

A wait can repeat indefinitely. Ctrl+C and communication failures leave
the remote command alone. Diagnostics on standard error include known
request and process IDs. If the start response is lost, the controller
repeats that start once with the same request ID. This avoids a duplicate
only while the agent retains the record. Running the controller again
creates a fresh request.

## Live output and logs

Add `--live` before `--` to read the binary `stdout` and `stderr` files
while the command runs. The controller reserves its own standard output
for the final JSON object. Each `--log` adds an absolute remote path or
pattern and implies live mode. Quote patterns to prevent local expansion.

```sh
uv run --locked controller.py --agent https://127.0.0.1:8443 \
  --ca agent-ca.pem --cert client.pem --key client-key.pem \
  --results run-01 --log '/var/log/app.log*' -- /opt/tests/run
```

The agent must accept the log request before the controller submits the
command. Collection includes existing content and files that appear later.
Match rotated names if a file might change names between polls or while
disconnected. Files that appear and disappear between polls can go unseen.

Read `logs/events.jsonl` in order. Each `segment` record maps a numbered
binary file such as `logs/000001` to a remote `path` and starting byte
`offset`. The `file` number belongs to one `response`. A rename keeps
the segment. A resume or truncation starts another, created when the
first bytes are committed. Quiet discoveries leave only journal entries.
Do not concatenate segments based solely on matching names and offsets.

Live summaries add `stdout_complete`, `stderr_complete` and, when logs
were requested, `logs_complete`. False means the controller exits with
status 2 even if the remote command succeeded. Read the remote outcome
from the summary when available. A log truncation, loss or read error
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
| `--stream-timeout` | 15 | Reconnect after this much inactivity. Must exceed the heartbeat interval. |
| `--connect-timeout` | 15 | Limit connection establishment. |
| `--read-timeout` | 90 | Limit ordinary read inactivity. Must exceed the 60-second process wait. |
| `--recovery-timeout` | 0 | Bound each continuous outage independently. Zero allows unlimited recovery. |
| `--log-drain-timeout` | 30 | Limit final log collection after learning the process finished, even while data arrives. |

Live reads retry transient network failures immediately, then with randomized
delays up to 30 seconds. Output resumes after the last complete frame kept.
Logs resume from the last committed cursor. Progress resets that operation's
recovery timer. A rejected HTTP request, TLS alert or malformed response ends
the affected operation. For unattended runs consider a finite recovery
timeout long enough to receive a heartbeat. A peer can reset the connection
without sending a TLS alert, which looks like a transient outage.

## Development

Run `uv sync --locked`, then use the following commands from this directory.

```sh
uv run --locked ruff format --check .
uv run --locked ruff check .
uv run --locked mypy .
uv run --locked pytest
```

For the native integration exercise set `CONTROLLER_INTEGRATION=1` in the
environment and run `go test -count=1 -run '^TestController$' ../../acceptance`.
The harness builds the agent and a test command and provisions temporary
credentials. Set `UV_PYTHON` to select the same interpreter for all steps.
Where Make is available, `make help` lists shortcuts and `make all` runs
the checks and integration exercise.
