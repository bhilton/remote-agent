# Python client

Use `remote_agent` to inspect an assigned agent over HTTPS and check its
release before preparing a workspace. This development wheel implements
inspection and version checks. [Command execution, file access and log
following](../docs/plan.md#supported-python-client) are planned.

## Install

Use Python 3.14 or 3.15. From the repository root, build the wheel and
install it into a separate consumer environment. On Windows use
`consumer\Scripts\python.exe` in place of `consumer/bin/python`.

```sh
uv build --package remote-agent-client --wheel --out-dir dist
uv venv consumer
uv pip install --python consumer/bin/python dist/remote_agent_client-0.0.0.dev0-py3-none-any.whl
```

The wheel contains the client and type information. Deploy the agent
executable for each target separately.

## Inspect a target

Supply the issuing agent CA bundle, the controller's certificate chain
and its matching unencrypted private key as PEM files. As specified in
[ADR 0008](../docs/adr/0008-mutual-tls.md), the client verifies the
agent certificate against the supplied CAs without matching the hostname.
Any agent with a valid certificate from those CAs can answer. Confirm
the target assignment independently and keep it stable throughout the job.

```python
from pathlib import Path

from remote_agent import Client, VersionMismatchError

with Client(
    "https://192.0.2.10:8443",
    ca=Path("agent-ca.pem"),
    cert=Path("client.pem"),
    key=Path("client-key.pem"),
    connect_timeout=10,
    read_timeout=30,
) as agent:
    info = agent.inspect()
    print(info.os, info.arch, info.version, info.boot_mode)
    try:
        agent.require_version(info, "1.2.3")
    except VersionMismatchError as error:
        print(f"Expected {error.expected}, found {error.actual}")
        raise
```

Each inspection sends one `GET /v1/agent` without retries or redirects.
The default connect and read inactivity timeouts are 15 and 30 seconds.
Both must be positive and at most `threading.TIMEOUT_MAX` seconds.
Share a client between threads in one process. Create a new
one in each worker. Use a context manager or call `close()` when done.

`AgentInfo` is an immutable snapshot. Version, OS and architecture allow
identification even when older agents lack other fields. Missing
observations are `None`. A successful request can still report blocked
execution. Before new work, check the intended environment, a nonempty
`instance_id`, the expected containment mechanism and affirmative
`request_index_complete`, `process_containment_available` and
`process_cleanup_ready` values. Inspect again after any transition.

`require_version` compares strings exactly and makes no request. The
development version cannot distinguish builds. The framework supplies
its pin explicitly and decides how to handle a mismatch.

## Errors

Catch `RemoteAgentError` for all client failures or handle specific
subclasses. Keep inspection failures separate from a version mismatch.

| Exception | Meaning |
| --- | --- |
| `ConfigurationError` | Invalid local settings or credentials, or use after close |
| `TLSError` | TLS handshake or certificate verification failed |
| `TransportError` | Communication failed, including `AgentConnectionError` and `AgentTimeoutError` |
| `ProtocolError` | The reply could not be interpreted safely |
| `AgentError` | The agent returned an HTTP error with `status`, `code` and `message` |
| `VersionMismatchError` | The supplied snapshot differs from the expected release |

## Development

The package and example share the repository's `uv.lock`. Run these
checks from `python/` with `UV_PYTHON` set to the desired minor version.

```sh
uv run --locked ruff format --check .
uv run --locked ruff check .
uv run --locked mypy .
uv run --locked pytest
```

Set `PYTHON_CLIENT_INTEGRATION=1` and run
`go test -count=1 -run '^TestPythonClient$' ../acceptance` to build
and install the wheel outside the checkout. The test type-checks a
consumer and compares its live inspections to the Go client's results
before and after agent replacement. It also checks an untrusted CA and
an unavailable agent. The [example controller](../examples/controller/README.md)
then runs its HTTPS workflows using the same installed wheel.
