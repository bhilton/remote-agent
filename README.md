# remote-agent

An agent that runs on a system under test, carries out work sent from a remote
controller, and reports results back.

The agent requires [mutual TLS](docs/configuration.md#mutual-tls) unless
started with `--dev` for local testing. It
starts, tracks and stops processes, serves their captured output, reads and
writes files, and follows log files through rotation. See
[the plan](docs/plan.md) for milestone status and [the design](docs/design.md)
for requirements.

The [Python client](python/README.md) inspects an HTTPS agent and checks
its version. The [example controller](examples/controller/README.md)
also runs commands, transfers files and follows logs.

[Try a published release on Ubuntu or Windows](docs/installation.md) to
install both components, run a command and recover a lost reply without
a checkout.

## Development

On Linux and macOS, run `make` at the repository root to list the
targets. Use GNU Make 3.81 or later, the Go version in [go.mod](go.mod)
and uv. The race detector also needs a C compiler. Python commands use
the workspace lock and respect `UV_PYTHON`, for example
`UV_PYTHON=3.15 make check`.

| Command | Use |
| --- | --- |
| `make build` | Build the native agent at `./remote-agent` without cgo. |
| `make run` | Build and start the agent on `127.0.0.1:8443` in [developer mode](docs/configuration.md#developer-mode), without authentication or encryption. |
| `make format` | Format Go and Python files and apply safe Ruff fixes. |
| `make check` | Check formatting, modules and types, lint and run Go and Python tests. |
| `make all` | Run `check`, the Go race detector and the installed-wheel integration test. |
| `make check-release` | Test [release assembly](docs/release.md) from a clean Git checkout. |

Use `make check` or `make all` with uncommitted changes. On macOS,
`make test-go GOFLAGS=-short` skips cases that listen on every interface
and can trigger a firewall prompt.

Windows developers can run `go test ./...` and the direct uv commands
for the [client](python/README.md#development),
[controller](examples/controller/README.md#development) and
[workload](examples/workload/README.md) without Make.
