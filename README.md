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
