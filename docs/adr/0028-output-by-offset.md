# 0028. Captured output is read by offset, and a wait is answered by the runner's end

- **Status:** accepted
- **Date:** 2026-12-07

## Context
Captured stdout and stderr are files that the process writes itself
([ADR 0005](0005-processes-write-output-directly-to-files.md)). A client reads
them as plain bytes, resumes after an interruption from the last byte it
received, and can follow them while the process runs
([ADR 0012](0012-http-api.md)). A waiting client normally learns of the end of a
process within one second ([ADR 0016](0016-waiting-for-completion.md)), and
the agent must do next to nothing while nothing happens (PERF-1).

## Decision
**Reading.** `GET /v1/processes/{id}/stdout` and `.../stderr` return the bytes
from the query parameter `offset` on, with status 200. The default media
type is `application/octet-stream`. Without `follow` the response has a
`Content-Length` and ends at the size measured for that read.

**Following.** With `follow=true` the response stays open and carries bytes as
they are written. It ends normally only when the process has finished and
every byte up to then was sent. In every other case, such as the agent
stopping, the agent cuts the connection, so the response ends abnormally and
the client can tell. The client resumes by asking again with `offset` set to
the number of bytes it has.

**Framed following.** With `follow=true` a client can request
[heartbeats](0046-live-stream-heartbeats.md) with `heartbeat_seconds`.
The response then uses `application/vnd.remote-agent.output`. Resume counts
only payload bytes from complete data frames. Without the parameter the
response remains raw.

**Errors.** An offset past the end of the output is refused with status 416
and the code `offset_out_of_range`. A stream that is not captured in a file of
its own is status 404 with the code `output_not_captured`.

**Waiting.** `wait=finished` takes a `timeout` in whole seconds, 60 by default
and at most 3600.

**How the agent notices.**
- The agent waits for each runner it started, as a parent waits for a child.
  When the runner ends, the agent checks the records and wakes waiting
  requests. They need no polling while the runner is active.
- A wait for an adopted runner checks the records every 250 ms.
- The agent polls followed output every 100 ms while a client follows it
  ([ADR 0033](0033-following-files.md)).

## Alternatives considered
- **The `Range` header.** It is the standard way to read part of a resource,
  and download tools can resume with it. A followed read has no end, and a
  `Content-Range` header cannot say that. Read and follow would then work
  differently, and the standard library's handling of ranges answers errors
  in its own format, not the API's.
- **Requiring framed or encoded output for every read.** Output is
  arbitrary bytes. Framing adds overhead without helping a plain read.
- **Ending a followed read with a trailer or a final marker.** A marker can be
  confused with output. HTTP already tells a complete response from a broken
  one.
- **Reading the records at intervals for every wait.** Simpler, with one
  mechanism, but a client that waits two days for a process would make the
  agent wake up several times a second for all of it.

## Consequences
- One parameter, `offset`, serves reading, resuming and following.
- [File content](0032-file-access.md) also supports `offset` and `follow`.
  Plain file downloads additionally accept a single byte range.
- An output file is only ever appended to, so an offset a client holds stays
  valid for as long as the record exists.
- A child [kept after exit](0018-leftover-child-processes.md) can write
  after the agent sees completion and drains the file. A followed read
  can miss these later bytes.
- Polling adopted runners can add a polling interval to the delay before
  a waiter learns of completion. Storage and scheduling can add more
  (ADR 0016).
