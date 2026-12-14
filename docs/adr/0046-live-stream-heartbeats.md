# 0046. Request application heartbeats on live streams

- **Status:** accepted
- **Date:** 2026-12-14

## Context
Commands can run quietly for days (PROC-4). A controller following output
and logs (LOG-1 to LOG-3) needs to distinguish silence from a stalled
stream. A TCP intermediary can answer probes while the agent is unreachable.
A successful request on another connection says little about this stream.
Simulated systems can take longer to respond than native machines.

## Decision
Accept an optional `heartbeat_seconds` parameter on followed process stdout
and stderr and on continuous file following. It sets the quiet interval
for that request in whole seconds from 1 through 300. Reject it with HTTP
400 on output reads without `follow=true` or file following with `once=true`.
Sending data restarts the interval. The same loop that delivers data
checks when a heartbeat is due. The interval is a scheduling target on the
agent. A slow poll, blocked read or delayed write can postpone delivery.
An independent timer writing heartbeats could mask a stalled reader or
split a frame. The client chooses its own read timeout to allow for
scheduling and network delays.

On captured output, omitting the parameter preserves the raw byte stream
of [ADR 0028](0028-output-by-offset.md). Supplying it selects
`application/vnd.remote-agent.output`. Each frame starts with a line of
JSON. A `data` event carries the absolute byte offset and `len`, followed
immediately by that many raw bytes (1 to 65,536). The limit bounds the
memory a client needs to buffer a payload. Send available bytes without
waiting to fill a frame. A `heartbeat` event has no payload and does not
advance the offset.

Deliver only complete frames. A clean end requires both normal HTTP
completion under [ADR 0028](0028-output-by-offset.md) and a frame boundary.
If a header or payload is interrupted, discard the incomplete frame and
report an error distinct from normal EOF. Resume from the requested offset
plus the bytes in complete data frames the caller kept. This avoids keeping
partial decoder state across connections.

Readers ignore unfamiliar fields and skip unfamiliar events, consuming
any declared payload under the same size limit. Only `data` advances the
offset. Reject malformed frames and data whose offset differs from the
requested offset plus the number of output bytes already delivered.

On file following, repeat the cursor when quiet as specified in
[ADR 0033](0033-following-files.md). Use 15 seconds when the parameter
is absent.

In Go, keep `ProcessOutput` byte-oriented. Add `FollowOutput` with
`FollowOutputOptions` for the offset and heartbeat interval. Its stream
exposes data and heartbeat events through `Next` and supports `Close`.
Before decoding, `FollowOutput` requires HTTP 200 and the media type
`application/vnd.remote-agent.output`. Close and reject an unexpected
response because arbitrary raw output can resemble a valid frame.
Never fall back to raw output.

Add `HeartbeatSeconds` to `FollowOptions` for file following. Zero selects
15 seconds in both calls. `FollowOutput` sends 15 explicitly because
omitting the parameter would select raw output. `Follow` omits it so the
server default applies and one-shot requests remain valid.

## Alternatives considered
Any in-band marker in raw output could also be command output. A separate
media type lets a reader check which framing to expect. Reusing the file
event contract would give a single output stream file identities and
cursor semantics it does not need.

## Consequences
Clients can detect a stalled stream without routinely reconnecting healthy
quiet streams. They must count only output bytes when resuming by offset.
The Python controller's timeout policy remains separate from the protocol.
