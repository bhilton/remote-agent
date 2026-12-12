# 0027. A start request is recorded first, checked strictly and safe to repeat

- **Status:** accepted
- **Date:** 2026-12-07

## Context
`POST /v1/processes` starts a process ([ADR 0012](0012-http-api.md)). A client
can lose the answer to it, through a dropped connection or an agent restart,
and must then be able to find out whether the process exists without starting
it twice. The API only ever grows within `/v1`, so an agent will receive
requests written for a newer version. Process records must be on disk before
the process starts ([ADR 0003](0003-single-process-no-resume.md)), and a
runner, not the agent, starts the command
([ADR 0009](0009-per-process-runner.md)).

## Decision
**Process IDs.** The agent names a process with a ULID: 26 characters that
hold the time of acceptance and 80 random bits. IDs sort in the order the
processes were accepted, which is the order of a list. The ID is also the name
of the process directory. What the time part holds when the clock is behind
the newest ID is in [ADR 0039](0039-process-list-in-pages.md).

**Answering.** The agent answers a start request once the request is on disk
and the runner is started. That is normally before the command runs, and the
state in the answer is then `accepted`. A command that cannot be started is
not an error of the request: the process finishes with the outcome
`start_failed`. The same holds when the runner itself cannot be started.

**Repeating.** A request may carry a `request_id` chosen by the client.
- The first request with a `request_id` starts a process and is answered with
  status 201.
- A later request with the same `request_id` and the same content starts
  nothing and is answered with status 200 and the process of the first
  request, as it is now.
- A later request with the same `request_id` and different content is refused
  with status 409 and the code `request_id_reused`.
- The `request_id` is part of the request record, so this also holds after an
  agent restart, for as long as the record exists.
- A request without a `request_id` always starts a process.

**Strictness.** A field in the request body that the agent does not know is
refused with status 400 and the code `invalid_request`. So is a query
parameter that an endpoint does not know, on every endpoint.

**Defaults.** Both streams are captured to files. Without `cwd` the process
runs in the agent's working directory. `env` is added to the agent's
environment. The request body is limited to 16 MiB.

**Finding the program.** A program that `argv` names without a directory is
looked up in the `PATH` that the command will run with: the one that `env`
sets, and the agent's when `env` sets none. On Windows the same holds for
`PATHEXT`, and the names of both variables are matched without regard to
case, as Windows itself does. A program that is found through an entry of
`PATH` that is not an absolute path is not run; the start fails. The shell
that runs a script is found by the agent in its own `PATH`, because the agent
chooses the shell, not the request.

**Lists.** `GET /v1/processes` returns the processes the agent has records
of, oldest first, and can be narrowed by `state` and by `label=name=value`.
It answers in pages ([ADR 0039](0039-process-list-in-pages.md)).

## Alternatives considered
- **Requiring a `request_id`.** It would make every client safe, but it makes
  the API awkward to explore with ordinary HTTP tools, which ADR 0012 counts
  as a strength.
- **Ignoring unknown fields**, as the configuration file does (ADR 0019). A
  field such as a deadline changes what the process does. An agent that
  dropped it would run the process without a deadline and say nothing. The
  configuration file is different: there a file for a newer agent must still
  start an older one, and security settings fail closed.
- **Looking the program up in the agent's `PATH`, whatever `env` says.** It
  is what starting a program does when nobody decides otherwise. A client
  that sets `PATH` to reach a tool it has just put on the machine expects the
  command to find that tool, as it would after `PATH=... tool` in a shell.
  It got `start_failed` instead and had to send the full path or a script.
- **Answering only once the command runs.** The answer would carry the
  process ID of the command and a failed start at once. It also makes the
  start request wait on a second process, and a client still needs the wait
  request for everything after that.
- **Treating a reused `request_id` as a repeat whatever the content.** The
  client would be handed a process that does something other than it just
  asked for.
- **Sequence numbers or UUIDs as IDs.** A sequence needs a counter that
  survives restarts and repeats after the state location is cleared. A UUID
  does not sort by time.

## Consequences
- A client that sends a `request_id` can repeat a start after any failure and
  cannot start the process twice.
- The state `accepted` is visible to clients, briefly, after every start.
- A client written for a newer agent gets a clear refusal from an older one
  instead of a process that silently lacks a feature. Fields for stopping and
  deadlines, which are built in M2, are refused until then.
- The `request_id` is remembered for as long as the process record exists.
  After the record is removed, the same `request_id` starts a new process.
- A request whose `env` sets a `PATH` must have the program's directory in
  it. The agent's own `PATH` is not searched as well, so a request that
  narrows `PATH` and names a program that is only in the agent's fails to
  start.
- The runner looks the program up itself when the request sets `PATH`. The
  standard library looks only in the `PATH` of its own process.
- A request record that was written while its runner was never started, which
  can only happen when the agent dies in between, stays `accepted`. Startup
  reconciliation in M2 gives it an outcome.
