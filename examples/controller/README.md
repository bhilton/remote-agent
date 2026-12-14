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
