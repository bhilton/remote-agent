# 0042. Connections have an idle limit and no other

- **Status:** accepted
- **Date:** 2026-12-12

## Context
[ADR 0035](0035-limits-on-connections.md) answered defect F11 of the review
after M3 with three things: a connection with no request in progress is
closed after a time, a stall guard ends a transfer in which no byte moves,
and the number of connections open at a time is limited.

The review for excess
([review-2026-12-simplicity.md](../review-2026-12-simplicity.md), S1) held
each against the requirements.

- No requirement asks for the stall guard or for the limit on open
  connections. F11 was a behaviour that a reviewer reproduced. Nothing in
  section 3 of `design.md` was broken by it.
- Both defend against a client that hangs or opens connections by mistake.
  The clients are a few controllers, and each has full access
  ([ADR 0007](0007-every-authenticated-client-has-full-access.md)).
- Together they were the largest item of the review: 257 lines for the
  stall guard, whose rules followed from how the HTTP/1 server of Go's
  standard library uses the deadlines of a connection, 158 lines for the
  limit with a wrapper around every connection, about 1,200 lines of tests,
  two settings, one error code and four standing rules in the project
  instructions. The rule that the agent speaks HTTP/1.1 only was justified
  by them as well ([ADR 0037](0037-http-1-1-only.md)).
- Removing both before adding mutual TLS avoided carrying their
  connection handling into the TLS implementation.

## Decision
The agent keeps what bounds a connection that nobody uses:

- A connection on which no request is in progress is closed after
  `connections.idle_timeout_seconds`, 120 by default. A whole number of
  seconds from 1 to 86400. There is no value that turns the limit off.
- A connection has ten seconds to send its request headers. Go also uses
  that fixed limit for the TLS handshake.
- The keep-alive probes of the operating system stay on for every
  connection, as Go turns them on by default. The agent sets none of their
  values.

The server has no limit on a whole request or a whole response, as before:
a transfer of any size (FILE-2), a wait for a process (PROC-9) and a follow
(LOG-3) are long on purpose.

The agent no longer has:

- **A stall guard.** It sets no deadline for a read of a request body or a
  write of a response. Status `408` and the code `request_timeout` leave the
  API.
- **A limit on open connections.**
- The settings `connections.stall_timeout_seconds` and
  `connections.max_open`. A configuration file that still names one gets the
  warning for a setting the agent does not know
  ([ADR 0019](0019-configuration.md)).

## Alternatives considered
- **Keeping both (ADR 0035).** See the context: a cost of that size with no
  requirement behind it.
- **Keeping the limit on open connections alone**, as the smaller of the
  two. Without the stall guard a hung client does not give its connections
  back, so the limit would turn enough hung requests into an agent that
  accepts nobody.
- **Keeping the stall guard alone.** It is the larger part and the one tied
  to the inside of the standard library's server, and no requirement asks
  for it either.
- **A fixed idle limit in place of the setting.** The acceptance suite could
  then not show that an idle connection is closed without waiting two
  minutes for it.
- **The server's own timeouts for a whole request and a whole response**, as
  the cheap replacement for the stall guard. They would end every large
  transfer on a slow link, every wait and every follow.

## Consequences
What is lost:

- **A client that is alive but hung keeps what its request holds until the
  client is ended or the agent restarts**: one connection, the open file of
  a download or a follow, and for an upload the temporary file beside its
  target.
- A request whose body stops arriving is not answered. It waits for the
  rest for as long as the connection lasts. That also holds for a request
  that the agent refuses without reading its body: the server reads what
  is left of a small body before it sends the answer.
- A client that vanished without closing its connections, by losing its
  network or its power, is found by the keep-alive probes while the agent
  reads from it or has nothing to send. With the defaults of the Go release
  in `go.mod` that takes nine probes without an answer, 15 seconds apart,
  the first after 15 seconds without traffic. Not measured here.
- **A write to a client that vanished lasts until TCP gives up sending
  again**, about 15 minutes on Linux with its default settings (the figure
  of the review, from the documented behaviour of the system, not measured
  here). The file of that transfer stays open until then.
- Nothing but the operating system's limit on open files bounds how many
  connections are open. A client that opens connections in a loop by
  mistake can reach it, and then the agent can also no longer open a log
  file, a record or a file that a client asks for. What fails first is a
  matter of chance.
- Of defect F11, the idle connection stays fixed. An upload that stops
  arriving is held open again, and nothing caps connections, waits or
  follows. Both are accepted by this decision.

What follows otherwise:

- A client sets its own time limits for a transfer that stands still, and
  closes the connection when one passes. Recovery depends on the
  [operation](0012-http-api.md). Restart interrupted archives from the beginning.
  Retry uploads only under the [replacement rules](0032-file-access.md).
- A client that keeps connections for reuse must be ready for the agent to
  close an idle one, as before.
- The removal of `408` and `request_timeout` preceded client adoption
  ([ADR 0021](0021-repository-layout-and-client.md)).
- The agent still speaks HTTP/1.1 only, for a reason that does not rest on
  the two mechanisms ([ADR 0037](0037-http-1-1-only.md)).
- The stall guard, the limit and their tests are in the history of the
  repository up to commit `2958335`. A requirement to bound what a hung
  client holds would start from there.
