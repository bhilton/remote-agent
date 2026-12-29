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

Under normal conditions a waiting client learns the outcome within one
second of `finished_at` (PROC-9). Measure from the recorded outcome,
including publication and delivery. Storage, scheduling and communication
can extend the interval. A wait timeout limits waiting for a change.
Reading the record and delivering the response can take longer.

The runner flushes the outcome synchronously ([ADR 0004](0004-evidence-is-best-effort-on-disk.md)).
When a runner the agent started exits, the agent checks the records
and wakes subscribers. An adopted runner cannot signal its new agent,
so the agent periodically checks its records. A fresh lookup can see
the outcome before an outstanding wait returns.

The [Windows measurements](../experiments/2026-12-windows-process-wait.md)
show that a flush alone can take more than a second. Check notification
and the returned outcome under concurrent load. Qualify end-to-end
latency separately on an otherwise idle target with responsive storage,
a stable clock and a loopback connection. Check every sample in both
modes. A missed target warrants investigation even if a rerun passes.

There is no completion callback in `/v1`.

## Alternatives considered
- **Defer the final flush.** A hard reboot can lose the outcome the client
  just observed. Writes and closes can still stall.
- **Signal before publication.** A separate notification path would have
  to reconcile early answers with disk reads and restart recovery.
- **Client polling.** Either slow to notice or wasteful.
- **A callback to a URL when the process finishes.** Needs no open connection,
  but it is a second delivery path with its own retries and authentication,
  the client must run a receiver, and a hung SUT never calls. The client would
  still need the waiting request as a backstop.
- **One event stream for all processes.** Useful with many processes per
  agent. Only a few run at once, so it is not needed.

## Consequences
- One mechanism, with no state held per client.
- Read the current state from disk after a reconnect. A missing reply
  cannot establish process state or agent availability. Keep the original
  process and request IDs for recovery. A late reply alone cannot justify
  starting the command again.
- A client holds one open request per process it is waiting on.
- A callback can be added later as an optional field on the start request
  without breaking `/v1`.
