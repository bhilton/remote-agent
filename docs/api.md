# Integrate with the HTTP API

Use this guide when implementing a controller over HTTP/1.1. The
[OpenAPI contract](../api/openapi.yaml) defines the shipped endpoints,
parameters, response schemas and error codes. For a Python controller,
start with the [Python client](../python/README.md#run-a-command).

## Connect to the assigned target

Use [mutual TLS](operations.md#provision-credentials-and-configuration).
Present the client certificate and verify the agent's chain against the
provisioned agent CA. The protocol uses chain verification without hostname
matching. Another machine trusted by that CA could answer at a reassigned
address. Verify the assignment independently before submitting, retrying
or resuming. Stop if the target is uncertain. Every trusted client can
run commands and access files with the agent account's privileges.
Only [developer mode](configuration.md#developer-mode) uses plain HTTP.

Connect from a controller process. The agent refuses requests with an
`Origin` header. Send UTF-8 JSON with `Content-Type: application/json`
for control bodies. Set client timeouts even for uploads and downloads
because the agent imposes no overall request deadline.
The agent rejects unknown request fields and query parameters. Ignore
extra response fields. For API errors, branch on the HTTP status and
`error.code`. The wording of `error.message` can change. A failed handshake
or broken stream can leave you without a JSON error.

## Run one command

This transcript uses a target with `/bin/echo`. It shows request paths,
the start body and selected response fields. Headers other than the request
content type are omitted. Use fresh IDs from your own exchange.

### 1. Inspect before preparing the workspace

```http
GET /v1/agent HTTP/1.1

HTTP/1.1 200 OK

{
  "instance_id": "WKXKZ7ADUITIILW4MFYN66KDUH",
  "request_index_complete": true,
  "process_containment_available": true,
  "process_cleanup_ready": true
}
```

Check the expected release, OS, architecture and containment policy.
Require all three readiness flags above before preparing new work.
The agent checks again at admission. A ready agent may still be running
other commands, so coordinate exclusive workspace access separately.
See [troubleshooting](operations.md#troubleshoot-the-agent) for refusals.

### 2. Save the request and submit it

Generate a unique `request_id` and copy the inspected `instance_id` into
`expected_instance_id`. Save the target assignment and complete request
body before sending. A worker can disappear before recording the reply.

```http
POST /v1/processes HTTP/1.1
Content-Type: application/json

{
  "expected_instance_id": "WKXKZ7ADUITIILW4MFYN66KDUH",
  "request_id": "a93812b9-3be7-445d-b3a6-84808a44ab2f",
  "argv": ["/bin/echo", "ready"],
  "timeout_seconds": 30,
  "capture": {"stdout": "file"}
}

HTTP/1.1 201 Created

{"id":"01MB47RD914953K6ESGNXGN5GX","state":"accepted"}
```

Save the returned process `id`. A new submission returns 201. A matching
repeat of a retained request returns 200 with the same process ID.
Either response can already show `finished`, even with `start_failed`.
For a missing reply, follow [recovery](#recover-a-lost-reply) below.

### 3. Wait by process ID

```http
GET /v1/processes/01MB47RD914953K6ESGNXGN5GX?wait=finished&timeout=10 HTTP/1.1

HTTP/1.1 200 OK

{"state":"finished","outcome":"exited","exit_code":0}
```

Three limits apply independently.

- The query `timeout=10` limits how long the agent waits for a change.
  Delivery can take longer. If the state is `accepted` or `running`,
  repeat the GET while the controller still has time.
- The start field `"timeout_seconds": 30` tells the runner when to begin
  stopping the command. Termination and cleanup can take longer.
- The controller enforces its own deadline across requests. Closing a
  connection leaves the command under runner supervision. To request a
  stop, send `POST /v1/processes/{id}/stop` and observe the final state.

Record `outcome` before interpreting `exit_code`. A stopped or timed-out
command can also have an exit code. An `interrupted` command may have
produced effects even without a recorded start. Check
[cleanup](architecture.md#stopping-and-cleanup) before reusing resources.

**Stop reporting errata (v0.1.0 onward).** When `stop` is present,
`stop.forced` reports recorded runner escalation, including during
leftover cleanup. The runner can record that decision before a command
exits voluntarily. A failed write can also hide escalation.
`leftover_children_stopped` is a best-effort count taken before cleanup
after ordinary exit. Do not use either field to count successful kills
or decide that a workspace is safe to reuse. See
[ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md#published-contract-errata).

### 4. Collect captured output

```http
GET /v1/processes/01MB47RD914953K6ESGNXGN5GX/stdout HTTP/1.1

HTTP/1.1 200 OK

ready
```

The body contains six bytes including the trailing LF. Read separately
captured stderr at `/stderr` under the same process. Save evidence before
removal or expiry. A recorded exit cannot guarantee every write succeeded.

## Recover a lost reply

Recheck the target and environment. **If permission to execute has expired,
use only reads.** Even an identical POST could launch the command for the
first time if the original submission never arrived.

| What survived | How to observe without submitting |
| --- | --- |
| Process ID | Read `GET /v1/processes/{id}` and compare the returned `request_id` with the saved value before acting. |
| Only the request ID | List `GET /v1/processes` without filters. Pass each `next` as `after`, even on an empty page. Continue until `next` is absent and look for a unique matching `request_id`. |
| No reliable match | Leave execution uncertain. [Reconcile possible effects](operations.md#before-you-repair-or-retry) before authorizing another run. |

A listing can change during pagination and cannot verify the request
body. A missing record or a later refusal cannot rule out earlier execution.
An outstanding submission can also arrive after the scan. A lookup miss
does not authorize a retry or conflicting work.
Even a start returning 500 can follow acceptance. A 404 during a start
with a wait or output read can mean the finished record was removed.

Replay only while execution remains authorized and you can rely on
retention. Resend the original body, including the original
`expected_instance_id`. A replacement agent can resolve a matching
retained request. Never refresh the instance ID to get past a refusal.
Removal or expiry can free a request ID on the original serving instance.
An anonymous submission has no duplicate protection. See
[command supervision and recovery](architecture.md#command-lifetime).

## Transfer files

Encode each absolute target-native path as a query parameter. Keep the
source stable throughout a download, including retries. Resume
`GET /v1/files/content` with `offset` equal to the bytes retained only
when you can establish continuity. A matching size alone proves little.
For an immutable artifact, verify the completed file against its expected
SHA-256 digest.

Send raw bytes with `PUT /v1/files/content`. Compare the returned `sha256`
with the local digest. A lost response or metadata failure can follow
successful replacement. Check the destination with `GET /v1/files/checksum`
before deciding whether to retry. Repeat with identical bytes and options
only while you still control the destination.

## Resume live streams

| Stream | Request | When to save progress |
| --- | --- | --- |
| Raw process output | Append `?follow=true` to the stdout or stderr path | Advance `offset` by the bytes retained for that process and stream. |
| Framed process output | Add `&heartbeat_seconds=15` to that request | Advance only by payload bytes from complete data frames. |
| Single file | `GET /v1/files/content?path=…&follow=true` | Save the byte offset with the data. Verify continuity before resuming. |
| Files through rotation | `GET /v1/follow?path=…` with one or more paths | Commit each group of events with its closing `cursor`. Resume on the same target with the same paths and that opaque cursor. |

For both framed protocols, read a JSON line through LF. If `len` is
present, validate it against the schema before reading exactly that many
raw bytes, even when skipping an unknown event. The next header follows
immediately. Reject process data frames whose offset differs from the
requested offset plus preceding data lengths. Discard partial frames on
disconnect.
For multi-file follow, discard the entire group lacking a closing cursor.
Resume from the last saved checkpoint.

Process output follow ends normally once the process finishes and the
agent sends through the file end it observes. Single-file follow has no
normal end or heartbeat option. Detected replacement, truncation or
removal breaks the stream. For continuous multi-file follow, quiet cursors
default to 15 seconds. Use `heartbeat_seconds` to change that interval.
Heartbeats are scheduling targets. Set your own read timeout to allow
for polling, storage and network delays.

To observe new writes to a shared log, take a baseline with
`GET /v1/follow?path=…&once=true&start=end` before triggering work.
Require normal completion with a final cursor and no error events.
Check for a `found` event for each required log. A wildcard can silently
match nothing if the agent cannot list a directory.
Resume with the cursor and omit `start` and `once`. Repeating `start=end`
could skip intervening writes. Use patterns that include rotated names.
An error with a path and no file number can occur before a saved file
is reopened. Keep the new cursor with the batch so that progress on
other files survives a retry. Pending positions count toward the
256-file limit. Review `lost`, `truncated` and `error` events for possible
gaps. Polling can miss transient files and some rewrites. See
[observation limits](adr/0033-following-files.md).

Order is per file. A replacement can deliver data before the old file
finishes draining. With `once=true`, check every group for errors even
when the response ends normally. A capacity warning means an observed
file could not be covered at that cursor, even if it appears later.

## Planned interfaces

[Self-update](plan.md#m8-self-update) and
[startup notification](plan.md#m9-startup-notification) are planned.
Use `GET /v1/agent` to check the serving instance after reconnecting.
