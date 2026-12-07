# 0016. Completion is delivered through a waiting request

- **Status:** accepted
- **Date:** 2026-12-06

## Context
A client needs to know promptly when a process finishes (PROC-9). Checking at
intervals forces a trade between delay and request volume. The agent is
passive (ADR 0001), and the SUT may hang or reboot at any moment.

## Decision
The client asks for the process record with `wait=finished` and a timeout.
The agent holds the request open and answers when the process finishes, or
with the current record when the timeout passes. The client then asks again.

The agent promises to answer within one second of the process finishing. The
acceptance suite measures this.

There is no completion callback in `/v1`.

## Alternatives considered
- **Checking at intervals.** Either slow to notice or wasteful.
- **A callback to a URL when the process finishes.** Needs no open connection,
  but it is a second delivery path with its own retries and authentication,
  the client must run a receiver, and a hung SUT never calls. The client would
  still need the waiting request as a backstop.
- **One event stream for all processes.** Useful with many processes per
  agent. Only a few run at once, so it is not needed.

## Consequences
- One mechanism, with no state held per client.
- Nothing can be missed: every answer is the current state, read from disk.
- Each answered wait also proves the agent is alive. A wait that does not
  answer in time tells the client the SUT is unreachable.
- A client holds one open request per process it is waiting on. With HTTP/2
  these share a connection.
- A callback can be added later as an optional field on the start request
  without breaking `/v1`.
