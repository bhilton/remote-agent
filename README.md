# Remote Agent

Remote Agent lets a test framework run and supervise commands on a target
machine, follow logs and collect files. The agent runs on the target.
The controller uses the synchronous [Python client](python/README.md)
to communicate with it over HTTPS.

## Getting started

**[Try a published release](docs/installation.md)** on a disposable Ubuntu
or Windows machine. Run both sides locally with temporary credentials,
check command output and recover a lost reply. Look for
`Installation verified`. You don't need Go or a checkout.

| Task | Start here |
| --- | --- |
| Deploy an agent | [Deployment guide](docs/operations.md) and [configuration reference](docs/configuration.md) |
| Integrate a test framework | [Framework integration guide](docs/framework-integration.md) · [Install the Python client](python/README.md#install) and [inspect the target](python/README.md#inspect-a-target) |
| Maintain a deployed agent | [Rotate credentials and manage storage](docs/operations.md#maintain-the-agent) or [troubleshoot a failure](docs/operations.md#troubleshoot-the-agent) |
| Recover after a failure | [Lost command reply](python/README.md#recover-a-lost-response) or [rescue boot with separate state](docs/recovery.md) |
| Build or change the software | [Development](#development) |
| Maintain a release | [Release procedure](docs/release.md) and [state compatibility](docs/state-compatibility.md) |

## How it works

```mermaid
flowchart TB
    subgraph controller["Controller"]
        client["Test framework using the Python client"]
    end
    subgraph target["Target machine"]
        agent["Agent"] -->|launches| runner["Runner per command"]
        runner -->|supervises| command["Test process and children"]
        agent <--> state[("Process records<br/>and captured output")]
        runner --> state
        agent <-->|file operations| files[("Workload files<br/>and artifacts")]
        command <--> files
    end
    client <-->|HTTPS with mutual TLS| agent
```

The framework assigns the target and chooses workspace paths. The agent
launches a runner for each tracked command. Process records and captured
output live in the agent's state directory. The controller can also read
and write files elsewhere on the target through the agent.

**Every trusted client has the agent account's privileges.** The shipped
Linux service runs as root by default. The Python client verifies the
issuing CA without matching the hostname, so confirm the assigned target
independently. See [mutual TLS](docs/configuration.md#mutual-tls).

| Event | What happens to a running command? |
| --- | --- |
| Controller disconnects | The command continues. Reconnect to the same target to inspect it. |
| Agent restarts | The runner can continue to supervise the command independently. |
| Target reboots | Running commands end. With retained state, recorded outcomes remain available and commands without a final outcome are reported as `interrupted`. |

The framework decides whether to run a command again. Collect output
before the agent [removes old process records](docs/configuration.md#the-file).
See [how the agent supervises a command](docs/architecture.md) for the
lifetime diagram and how the agent recovers an unfinished process.

## Using the Python client

Use the client directly to [run a command](python/README.md#run-a-command),
[follow live output](python/README.md#follow-live-output),
[collect application logs](python/README.md#collect-application-logs),
[upload files](python/README.md#upload-a-file) and
[resume downloads](python/README.md#resume-a-file-download).

For direct integration, the published wheel needs no source checkout.
The [example controller CLI](examples/controller/README.md) runs in the
repository's uv workspace and adds orchestration, recovery and evidence
collection. The [workload example](examples/workload/README.md) shows
how to monitor an asynchronous workload locally or through an agent.

## Platforms and releases

[Download a release](https://github.com/bhilton/remote-agent/releases)
and pin the same version for the Python client and agent. Each release has
one Python wheel, three separate agent binaries, a manifest and checksums.
The client is tested with Python 3.14 and 3.15.

| Agent binary | [Hosted installation check](docs/installation.md#verify-a-release-in-actions) |
| --- | --- |
| Linux x86-64 | Ubuntu 24.04 |
| Linux ARM64 | Ubuntu 24.04 |
| Windows x86-64 | Windows Server 2022 |

[Windows 10 qualification](docs/plan.md#verify-the-combined-workflow)
remains open. macOS is a best-effort development platform with no
published agent binary.

## Development

On Linux and macOS, run `make` at the repository root to list the
targets. Use GNU Make 3.81 or later, the Go version in [go.mod](go.mod)
and uv with Python 3.14 or 3.15. The race detector in `make race` and
`make all` also requires a C compiler. Select the interpreter with
`UV_PYTHON`, for example `UV_PYTHON=3.15 make check`.

| Command | Use |
| --- | --- |
| `make build` | Build the native agent at `./remote-agent` without cgo. |
| `make run` | Build and start the agent on `127.0.0.1:8443` in [developer mode](docs/configuration.md#developer-mode), without authentication or encryption. The HTTPS-only Python client cannot connect to this endpoint. |
| `make format` | Format Go and Python files and apply safe Ruff fixes. |
| `make check` | For routine edits, check formatting, modules and types, lint and run Go and Python tests. |
| `make integration` | Build and install the Python wheel in a fresh environment and exercise it against a real agent. |
| `make all` | Run `check`, the Go race detector and `integration`. |
| `make check-release` | Separately test the [release](docs/release.md) and installation scripts from a clean Git checkout. |

Run `make check` while editing and `make all` before opening a code PR.
Both work with uncommitted changes. For release or installation tooling,
also run `make check-release` from a clean checkout of your change.
On macOS, `make test-go GOFLAGS=-short` skips cases that listen on every
interface and can trigger a firewall prompt.

Windows developers can run `go test ./...` and the direct uv commands
for the [client](python/README.md#run-checks),
[controller](examples/controller/README.md#development) and
[workload](examples/workload/README.md#checks) without Make.
Run the three projects' checks one at a time because uv updates a shared
workspace environment. The client guide includes the PowerShell command
for the installed-wheel test. Check the CI results for Go formatting,
module consistency, vet, fix suggestions and race detection.

Use the [portable acceptance suite](acceptance/bundle/README.md) to test
a target without Go or a checkout. For changes to retained process records
or follow cursors, run the [compatibility checks](docs/state-compatibility.md)
from source.

## Project documentation

- [Go client](client/client.go), [HTTP integration guide](docs/api.md) and
  [OpenAPI contract](api/openapi.yaml)
- [Requirements and decisions by topic](docs/design.md) and
  [decision records by number](docs/adr/)
- [Roadmap](docs/plan.md), [evidence by milestone](docs/plan.md#completed-work-and-evidence)
  and [all experiment reports](docs/experiments/)
- [Dependency maintenance](docs/dependencies.md) and
  [coding agent workflow](docs/development-workflow.md)
