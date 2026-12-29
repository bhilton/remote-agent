# API v1

> **Draft for review.** This shows the shape of the whole API, including the
> parts that are not built yet. For the endpoints that exist,
> [`api/openapi.yaml`](../api/openapi.yaml) is the reference, and the
> acceptance suite checks every response against it
> ([ADR 0012](adr/0012-http-api.md), [ADR 0022](adr/0022-acceptance-harness.md)).
> Implemented so far: `GET /v1/agent`; for processes start, list, get, wait,
> stop, removal and reading captured output; every file operation; and
> following several files. The sections below say what each built endpoint
> accepts today.

## Conventions
- Base path `/v1`. Mutual TLS, except in developer mode.
- Control bodies are JSON in UTF-8. Times are RFC 3339 in UTC.
- File paths are absolute native paths passed in the `path` query parameter.
  A relative path is refused. The agent refuses no absolute path: a client
  that is let in can reach whatever the agent's account can
  ([ADR 0032](adr/0032-file-access.md)).
- Errors use the HTTP status plus
  `{"error": {"code": "not_found", "message": "..."}}`. `code` is a stable
  identifier that a client can test for, and codes are only ever added.
  `message` is for people, and its wording can change.
- Error codes so far:

  | Status | Code | Meaning |
  |---|---|---|
  | 400 | `invalid_request` | The request is not one the endpoint accepts. The message names the field or parameter. Also: a path with a name that the file system cannot hold, and an upload whose body did not arrive in full. |
  | 400 | `invalid_cursor` | The cursor of a follow request is not one this agent can read. |
  | 403 | `permission_denied` | The operating system refuses the agent's account this operation on this path. |
  | 403 | `origin_not_allowed` | The request has an `Origin` header, so it comes from a web page. The agent answers no web page ([ADR 0034](adr/0034-requests-from-a-browser.md)). |
  | 403 | `host_not_allowed` | The `Host` header does not name a loopback address or `localhost`. Only an agent in developer mode on a loopback address answers this. |
  | 404 | `file_not_found` | Nothing is at the path, or a directory on the way to it is missing. |
  | 404 | `not_found` | No endpoint has this path. |
  | 404 | `process_not_found` | The agent has no record of a process with this ID. |
  | 404 | `output_not_captured` | The stream of this process is not captured in a file of its own. |
  | 405 | `method_not_allowed` | The endpoint does not support the method. The `Allow` header lists the ones it does. |
  | 409 | `process_record_unresolved` | Startup recovery protects this process from removal. |
  | 409 | `cleanup_unconfirmed` | Linux cgroup cleanup or intentional release is unconfirmed. |
  | 409 | `agent_instance_changed` | The command targets another serving instance. An earlier attempt may have executed. |
  | 409 | `request_id_reused` | The `request_id` belongs to an earlier start request with different content. |
  | 409 | `not_a_file` | The operation needs a regular file, and the path names something else. |
  | 409 | `not_a_directory` | The operation needs a directory, and the path names something else. On Unix also: the path leads through something that is not a directory. Windows reports that as `file_not_found`. |
  | 409 | `directory_not_empty` | The directory holds something, and the removal was not asked for with `recursive`. |
  | 409 | `file_in_use` | Another program holds the file in a way that forbids the operation. This happens on Windows. |
  | 413 | `request_too_large` | The request body is larger than the endpoint accepts. |
  | 415 | `unsupported_media_type` | The request has a JSON body that is not sent with `Content-Type: application/json`. |
  | 416 | `offset_out_of_range` | The offset is past the end of the output or the file. |
  | 500 | `internal` | The agent failed to carry out the request, or the operating system refused a file operation for a reason that has no code of its own. |
  | 500 | `disk_full` | The operating system reported a full disk while the agent handled the request. |
  | 503 | `cleanup_unconfirmed` | New command refused because abandoned Linux cgroup work may remain. |
  | 503 | `containment_unavailable` | The selected containment mechanism failed its startup check. |
  | 503 | `request_index_incomplete` | The agent cannot launch new work or resolve a duplicate request ID. |

- For `disk_full` and `internal` the agent logs the error and returns
  its text in `message`. It can include paths inside the state location.
  Clients should use `code` for decisions because error wording varies.
- A request is checked strictly. A field in a JSON body or a query parameter
  that the endpoint does not know is refused with `invalid_request`, and so
  is a parameter given twice where one value is expected. An agent that dropped a field it does not know,
  such as a deadline, would run the process without it and say nothing
  ([ADR 0027](adr/0027-start-requests.md)).

- The agent closes a connection that has had no request in progress for 120
  seconds; the value is a setting. The headers of a request must arrive
  within ten seconds. The agent sets no other time limit and does not end a
  transfer that stands still. A client sets its own time limits, closes the
  connection when one passes, and resumes by offset or cursor as after any
  broken connection
  ([ADR 0042](adr/0042-connections-have-an-idle-limit-only.md)).

- A request from a web page is refused
  ([ADR 0034](adr/0034-requests-from-a-browser.md)). Any request with an
  `Origin` header is answered `origin_not_allowed`. A JSON body must be sent
  with `Content-Type: application/json`; a request without a body needs no
  `Content-Type`. An agent in developer mode on a loopback address also
  refuses a request whose `Host` header names anything but a loopback
  address or `localhost`.
- A path is matched exactly as written. One with a doubled or trailing slash
  is `not_found`; the agent never redirects.
- Within `/v1`, fields and endpoints are only ever added. This binds from the
  first release ([ADR 0021](adr/0021-repository-layout-and-client.md)).

## Agent
| Request | Purpose |
|---|---|
| `GET /v1/agent` | Version, operating system, architecture, start time, developer mode, boot identity and boot mode ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)). Optional OS release, effective account, elevation and working, state and temporary directories describe the agent at startup ([ADR 0050](adr/0050-target-inspection.md)). The result of the last update is added in M8. |
| `GET /v1/agent/versions` | Installed versions, which is current, which is the fallback |
| `PUT /v1/agent/versions/{version}?sha256=...` | Upload a version. The body is the binary. |
| `DELETE /v1/agent/versions/{version}` | Remove a version that is not in use |
| `POST /v1/agent/update` | Switch while idle. Return busy without queuing if work is active or liveness is uncertain. |

Agent description:
```json
{
  "version": "1.5.0",
  "os": "linux",
  "arch": "amd64",
  "started_at": "2026-12-07T10:15:00.123Z",
  "instance_id": "example-instance",
  "developer_mode": false,
  "request_index_complete": true,
  "process_containment": "cgroup",
  "process_containment_available": true,
  "process_cleanup_ready": true,
  "boot_id": "linux:6f1d",
  "boot_mode": "normal"
}
```
- `os` is `linux`, `windows` or `darwin`. `arch` is `amd64` or `arm64`.
- Compare `instance_id` for equality to detect agent replacement even
  on the same boot. It does not establish machine identity.
- `started_at` is when this agent process started. The same value appears
  in `state/agent/listen.json`.
- When `request_index_complete` is false, new starts and ambiguous IDs
  receive 503 `request_index_incomplete` until [repair and restart](configuration.md#incomplete-request-recovery).
  An earlier submission may have run. Unambiguous repeats still work.
- Check the [containment selection and availability](configuration.md#command-containment)
  before preparing a workspace. With a complete index and matching instance, an unavailable
  selection refuses new starts with 503 `containment_unavailable` while
  preserving retries of retained IDs.
- Also require `process_cleanup_ready: true`. This can change between
  requests. A new start checks again and returns 503 `cleanup_unconfirmed`
  without reserving an ID if abandoned Linux cgroup work might remain.
  Healthy concurrent commands can run while cleanup is ready.

## Processes
| Request | Purpose |
|---|---|
| `POST /v1/processes` | Start a process, optionally wait and include output |
| `GET /v1/processes` | List processes in pages, optionally filtered by state or label |
| `GET /v1/processes/{id}` | Describe a process, optionally wait and include output. |
| `POST /v1/processes/{id}/stop` | Interrupt: graceful request, then forced kill |
| `DELETE /v1/processes/{id}` | Remove the record and captured output of a finished process |
| `GET /v1/processes/{id}/stdout` | Captured stdout as bytes, from `offset` on. `follow=true` keeps the response open. |
| `GET /v1/processes/{id}/stderr` | Captured stderr as bytes, with the same options |

Everything in this table is built. In a start request, `interpreter` is not
built and is refused as an unknown field (Q49).

Stopping ([ADR 0014](adr/0014-stopping-a-process.md),
[ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md)):
- `POST /v1/processes/{id}/stop` has no parameters. It answers at once, with
  status 202 and the process as it is; the client waits for the end as for
  any process.
- The process and everything it started are asked to end. What is still
  running after the `grace_seconds` of the process is ended by force. The
  outcome is `stopped`.
- The request is safe to repeat. For a process that had already finished the
  status is 200, and the outcome stays what it was.
- A request that arrives after the command has ended by itself, while what
  it left behind is being stopped, is recorded and changes nothing else. The
  leftover processes are already asked to end, and the grace period that
  began when the command ended still applies. The outcome is `exited`.

Removing ([ADR 0030](adr/0030-removing-processes.md)):
- `DELETE /v1/processes/{id}` removes the records and the captured output of
  a finished process and answers with status 204. The process is unknown
  afterwards, and its `request_id` is free.
- Expiry skips records with unresolved or duplicate identities at startup.
  Deleting one returns 409 `process_record_unresolved`.
- A finished process with unresolved cgroup ownership is protected from
  expiry and deletion. On 409 `cleanup_unconfirmed` the request ID stays
  reserved. Retry after [cleanup or release](configuration.md#command-containment).
- Other unfinished processes are refused with status 409 and the code
  `process_not_finished`.
- The agent removes finished processes by itself once they are older than
  its age limit, 30 days unless the configuration says otherwise.

Listing:
- `GET /v1/processes` returns `{"processes": [...], "next": "..."}`, oldest
  first, in pages ([ADR 0039](adr/0039-process-list-in-pages.md)). `limit`
  is the most processes in one answer, 100 unless given and 1000 at most.
  `next` is there when more may follow; sending it as `after` gets the
  following page. A page can hold fewer processes than `limit` and still
  have a `next`: only an answer without one ends the list.
- `state=running` keeps the processes in that state. `label=name=value` keeps
  the processes that carry that label; given several times, a process must
  carry every one.

Start and lookup share two independent response options
([ADR 0043](adr/0043-wait-and-output-on-start.md)). For example,
`POST /v1/processes?wait=finished&timeout=30&include_output=true` waits up
to 30 seconds and returns the process with its output so far. A retry
with the same body and `request_id` can change either option.

- With `include_output=true`, each separately captured stream includes
  `data`, the first 64 KiB at most as base64, and `more`. If `more` is
  true, read the rest at the offset given by the decoded byte count.
  Later writes can add bytes even when `more` is false.
- `GET /v1/processes/{id}?wait=finished&timeout=60` normally delivers
  completion within one second of `finished_at`, including the time to
  record the outcome ([ADR 0016](adr/0016-waiting-for-completion.md)).
- `timeout` is in whole seconds, 60 when it is left out and at most 3600.
- If the timeout passes first, the process can still be `accepted` or
  `running`. The client asks again.
- Storage, scheduling or communication can delay a reply past the wait
  timeout. If the reply is lost, look up the same process ID. The delay
  alone cannot establish the outcome or whether the agent is reachable.

Start request:
```json
{
  "expected_instance_id": "example-instance",
  "request_id": "9f1c6c1e-...",
  "argv": ["/opt/tests/run", "--suite", "smoke"],
  "cwd": "/opt/tests",
  "env": {"MODE": "ci"},
  "capture": {"stdout": "file", "stderr": "stdout"},
  "timeout_seconds": 172800,
  "grace_seconds": 30,
  "labels": {"task": "1234"}
}
```
- Every new command needs the `instance_id` inspected in the intended
  environment as `expected_instance_id`. Preserve it across retries. A
  replacement can return a retained result. It refuses new work with
  the old ID before checking containment or cleanup. Never automatically
  update the ID on an uncertain submission ([ADR 0053](adr/0053-serving-instance-identity.md)).
- `request_id` makes the request safe to repeat while the intended target
  retains a unique record for the ID. If the client did not see the
  response and sends the same request again, it gets the process that was
  already started, with status 200 where the first answer had 201. The same
  `request_id` with different content is refused with `request_id_reused`
  ([ADR 0027](adr/0027-start-requests.md)).
- Without `wait` the answer comes once the request is recorded and the runner starts,
  normally with `"state": "accepted"`. A command that cannot be started is
  not an error of the request: the process finishes with the outcome
  `start_failed` and a `detail` that says why.
- The command is given in one of two forms
  ([ADR 0017](adr/0017-commands-as-script-or-argument-list.md)):
  - `argv`: an argument list, run directly with no shell.
  - `script`: shell text, passed through unparsed. The agent writes it to a
    script file and runs it with the platform's shell (`cmd.exe` on Windows,
    `bash` elsewhere). An optional `interpreter` names a different one. The
    file is UTF-8 ([ADR 0026](adr/0026-script-files.md)).
- `cwd` is an absolute path. Without it the process runs in the agent's
  working directory.
- `env` is added to the agent's environment and replaces variables of the
  same name.
- A program that `argv` names without a directory is looked up in the
  agent's `PATH`, not in one that `env` sets. A request that names its
  program that way and sets `PATH` in `env` (or `PATHEXT` on Windows) is
  refused with `invalid_request` and starts nothing: the client gives the
  program's full path or sends a `script`, whose shell looks programs up in
  the `PATH` of the request. Variable names are compared as the operating
  system compares them, so `Path` is refused on Windows only
  ([ADR 0027](adr/0027-start-requests.md)).
- The exit code of a script is whatever the shell returns.
- `timeout_seconds` is the deadline, counted from the start of the command.
  A process that is still running then is stopped as by a stop request and
  finishes as `timed_out`. The runner enforces it, so it applies while the
  agent is down. Without the field there is no deadline.
- `grace_seconds` is how long the process has to end after it was asked to,
  10 when it is left out. With 0 nothing is asked and everything is ended by
  force at once.
- `leftover_children` is `stop` (the default) or `keep`. It says what happens
  to processes the command started that are still running when it exits
  ([ADR 0018](adr/0018-leftover-child-processes.md)).
- `capture` values are `file` (the default), `discard`, or for stderr
  `stdout` to keep both in one ordered file.
- The body is limited to 16 MiB.
- `labels` are stored and returned unchanged, for the client's own use.

Start request with a script:
```json
{
  "expected_instance_id": "example-instance",
  "request_id": "5d0a2b7c-...",
  "script": "cd /opt/tests && ./run --suite smoke > run.log 2>&1",
  "timeout_seconds": 3600,
  "grace_seconds": 30
}
```

Process record:
```json
{
  "id": "01JEF3K8Q2...",
  "state": "finished",
  "outcome": "timed_out",
  "cleanup": "confirmed",
  "exit_code": 143,
  "stop": {"reason": "timeout", "requested_at": "2026-12-08T10:00:00Z", "forced": false},
  "accepted_at": "2026-12-06T10:00:00Z",
  "started_at": "2026-12-06T10:00:00Z",
  "finished_at": "2026-12-08T10:00:04Z",
  "pid": 4312,
  "argv": ["/opt/tests/run", "--suite", "smoke"],
  "labels": {"task": "1234"},
  "timeout_seconds": 172800,
  "grace_seconds": 30,
  "leftover_children": "stop",
  "leftover_children_stopped": 0,
  "capture": {"stdout": "file", "stderr": "stdout"},
  "stdout": {"size": 1048576}
}
```
- `id` is a ULID: 26 characters that sort in the order the processes were
  accepted.
- `outcome` is `exited`, `stopped`, `timed_out`, `start_failed` or
  `interrupted`.
- `exit_code` is there when the outcome is `exited`, and for `stopped` and
  `timed_out` when the command ended before force, even if children required
  force. It is omitted if the command's status cannot be distinguished
  from a forced exit. On Unix a command that a signal ended has 128 plus
  the signal number, as a shell reports it.
- `stop` is there from the moment a stop is asked for or the deadline
  passes, and stays. `reason` is `client` or `timeout`, and `forced` says
  whether anything was ended by force. It says that a stop was asked for;
  `outcome` says how the process ended. A command that had ended by itself
  before the stop reached it has the outcome `exited` and still reports the
  stop.
- For a finished Linux cgroup command, `cleanup` describes the command tree.
  `confirmed` means managed work is gone. `released` means the agent
  intentionally left children running after ordinary exit. They may
  have exited since then. If you see `unconfirmed`, read the process
  again to check progress. The command outcome stays the same. A missing
  field gives no assurance about surviving work.
- `leftover_children_stopped` counts the processes that the command left
  behind and that were stopped for that reason.
- `interrupt_reason` says why the outcome is `interrupted`: `reboot` when the
  system was restarted, `runner_lost` when the runner ended without recording
  an outcome ([ADR 0029](adr/0029-runner-lock-and-control-files.md)). Both
  are given whether or not the command had been started. An interrupted
  process without `started_at` has no start on record. Its command may
  have run to completion if the volume was full. `start_failed` says
  the command did not run.
- A script is reported by `script_file`, the name of the file in the process
  directory that holds its text, in place of `argv`.
- `stdout` and `stderr` are there for each stream that is captured in a file
  of its own. `size` is the number of bytes captured so far.

Reading output ([ADR 0028](adr/0028-output-by-offset.md)):
- `GET /v1/processes/{id}/stdout?offset=N` returns the bytes from `N` on, as
  `application/octet-stream`. Without `offset` it starts at the beginning.
- With `follow=true` the response stays open and carries bytes as they are
  written. It ends normally only when the process has finished and every byte
  was sent. When it ends in any other way, the client asks again with
  `offset` set to the number of bytes it has.

## Files
See [ADR 0032](adr/0032-file-access.md).

| Request | Purpose |
|---|---|
| `GET /v1/files/content?path=` | The bytes of a regular file from `offset` on. `follow=true` keeps the response open and sends bytes as they are appended. |
| `PUT /v1/files/content?path=` | Create or replace a file with the request body. Optional `mode` and `create_parents`. |
| `GET /v1/files/stat?path=` | Type, size, modification time and permission bits. Follows symbolic links. |
| `GET /v1/files/space?path=` | Current capacity and available bytes reported to the agent account for an existing directory. Follows symbolic links ([ADR 0050](adr/0050-target-inspection.md)). |
| `GET /v1/files/list?path=&recursive=` | Directory listing |
| `GET /v1/files/checksum?path=` | SHA-256 of a file, computed on request |
| `GET /v1/files/archive?path=` | A directory tree as one tar stream |
| `POST /v1/files/mkdir?path=` | Create a directory, with every missing one above it |
| `DELETE /v1/files?path=&recursive=` | Remove a file, an empty directory or, with `recursive=true`, a directory tree |

Directory creation accepts an optional JSON body. Omit it or send `{}`
to keep an existing directory and its contents (200). Send
`{"exclusive":true}` to require a new directory (201). If any entry
occupies the final name, even a dangling link, exclusive creation returns
409 `already_exists`. A controller can use this to detect stale workspaces.
After a lost response, a conflict cannot identify the creator. Parents
created along the way can remain after failure.

Writing ([ADR 0032](adr/0032-file-access.md)):
- An upload to a path that is a symbolic link replaces the link with the
  uploaded file, as a file that is moved to the path would. The file that
  the link led to is not touched. A link that leads to nothing is replaced
  by a new file, and a link that leads to a directory is refused with status
  409 and the code `not_a_file`. To write the file that a link leads to,
  name that file.
- A file that replaces another keeps its permission bits, and its owner and
  group as far as the agent's account may set them. Other hard links of the
  replaced file keep the old content. For a symbolic link, the file that
  the link led to is the replaced file in this respect.

Reading:
- A broken download is resumed by asking again with `offset` set to the
  number of bytes the client has, as for captured output.
- A read without `follow` also honors a `Range` header with one range of
  bytes, so that an ordinary download tool can resume. The answer is then
  status 206 with `Content-Range`. `Range` cannot be combined with `offset`
  or `follow`.
- A followed read of a file never ends normally, because a file has no end
  that the agent can know. It ends abnormally when the client closes it, the
  agent stops, or the file is truncated, written anew, renamed, replaced or
  removed. To
  follow a log through its rotation, use `GET /v1/follow`.

Writing:
- The agent writes the body to a temporary file beside the target, flushes
  it and renames it. Something that reads the path finds the old file or the
  new one, never a part. Failure before rename leaves the path unchanged.
  A metadata error or lost reply can follow a successful rename. Retry
  with identical bytes and options only while controlling the destination.
- A body that ends before all of it arrived, because the client stopped
  sending or the connection broke, is refused with `invalid_request`. The
  destination file stays unchanged.
- `mode` is the permission bits as an octal number, such as `0755`. Without
  it a replaced file keeps its bits and a new file gets `0644`. It has no
  effect on Windows.
- The answer is status 201 for a new file and 200 for a replaced one, and
  holds the description of the file with its `sha256`. To verify the
  upload, compare that value with the checksum of the bytes sent.
- The parent directory must exist unless `create_parents=true`. This creates
  missing directories as ordinary mkdir does. The mode applies only to the
  file. A failed upload can leave directories behind because other uploads
  may already be using them.

Listing:
- An entry holds `path`, `type` (`file`, `directory`, `symlink`, `other`),
  `size`, `modified_at` and, except on Windows, `mode`.
- A directory comes before what is in it, and the entries of one directory
  are in the order of their names.
- Symbolic links are listed and not followed.
- A listing holds every entry. Clients filter the names.
- A directory inside a recursive listing that cannot be read is listed with
  an `error`, and the listing goes on.

Removing:
- A directory that holds something is removed only with `recursive=true`.
- The root of a file system is never removed.

To pull a directory tree, a client either lists it recursively and reads each
file, where every read can resume, or requests the tree as one archive. The
archive is uncompressed tar with names relative to the directory. It holds
directories and regular files. A symlink naming the archive root is
followed. A selected child symlink is stored as a link without visiting
its target.

Repeat `include` and `exclude` to match case-sensitive relative names
with `/` separators on any target. A backslash in a pattern returns
400 `invalid_request` even on Windows. The root path still uses the
target's native syntax. Use `*`, `?` and character classes
within a component. A whole `**` component spans zero or more components.
For example, `include=logs/**&include=results.xml&exclude=**/*.dmp`
collects the log tree and a named result while omitting dumps. An include
of `logs` alone selects just the directory entry. Each matching member
appears once at its relative path. Omit includes to select everything.
Exclusions win and prune matching directories.

Finish writing before collection. A disappearing entry may be omitted
and a selector that matches nothing is valid. Verify required names
before cleanup. A required read error during streaming interrupts the
response. Read through HTTP completion and restart a failed transfer
from the beginning.

## Following several files
See [ADR 0033](adr/0033-following-files.md).

`GET /v1/follow?path=<file or pattern>&path=...&cursor=<token>&once=<bool>`

`path` is given up to 64 times. Each is an absolute path whose elements may
hold `*`, `?` and `[a-z]`; a wildcard never crosses a directory. Regular files
that match are followed, at most 256 at a time, and files that appear later
are picked up. A cursor with more than 256 positions or a missing checksum
at a positive offset is refused with `400 invalid_cursor`.

The response has the content type `application/vnd.remote-agent.follow` and
is a sequence of frames. A frame is one JSON line. A `data` frame is followed
by exactly `len` raw bytes of the file:
```
{"event":"found","file":1,"path":"/var/log/test/run.log","offset":0}
{"event":"data","file":1,"offset":0,"len":4096}
<4096 bytes>
{"event":"cursor","cursor":"..."}
{"event":"found","file":2,"path":"/var/log/test/run.log","offset":0}
{"event":"rotated","file":1,"offset":4096}
{"event":"cursor","cursor":"..."}
```
Content is never re-encoded, so binary logs are safe and there is no size
overhead.

| Event | Meaning |
|---|---|
| `found` | A file is followed from now on. `file` is its number in this response, and `offset` is where its content is delivered from. |
| `data` | `len` bytes of the file follow, which belong at `offset`. |
| `renamed` | The file has a new name, `path`, which matches as well. It is still followed. |
| `rotated` | The file lost its name to another file. It was delivered to its end, at `offset`. |
| `truncated` | The file no longer holds what was delivered: it became shorter, or it was emptied and written anew. Its content is delivered again from offset zero. |
| `removed` | The file was removed. It was delivered to its end, at `offset`. |
| `lost` | The file that the cursor knew as `path` cannot be found, or no longer holds what the cursor counted as delivered. What it held past `offset` cannot be delivered. |
| `error` | A problem is reported once. A failed read is retried on the next pass unless the file is ending after rotation or removal. In that case the agent gives it up. |
| `cursor` | Ends a group of frames. |

To skip an unknown event, consume the raw bytes declared by `len`, if
present, before reading the next JSON line.

Frames come in groups that end with a `cursor` frame. A client acts on a
group when its cursor has arrived and keeps that cursor. After a response
that broke off it asks again with the cursor, and the agent goes on after
that group. The agent keeps nothing about a client, so a cursor is also good
after the agent was restarted. A client treats it as opaque.

Following is made for files that are only appended to. For such a file a
client that keeps to the cursors receives every byte once and in order,
through renames, rotation by renaming and a broken connection. Where the
agent can tell that this does not hold, it says so with `truncated`, `lost`
or a read `error`.

A file that held a followed name only between two looks, or only while the
client was away, is not seen under that name, and the agent cannot report
it. A client that must not miss a rotated file lets a pattern match the
names that rotation gives: `app.log*` and not `app.log`.

A cursor frame arrives at least every 15 seconds, so that a client can tell
quiet files from an agent it no longer reaches. Without `once` the response
never ends normally. With `once=true` it ends with a cursor as its last
frame. By default it delivers what is there.

For a log shared by several test cases, request `once=true&start=end`
before triggering the next case. Leave out `cursor`. Each `found` carries
the observed end of that file. No data frames are sent. Even an empty
match set yields a cursor. The files are observed individually.
A file that fails during the checkpoint is omitted from the cursor
without retry. Wildcard expansion can miss a directory that cannot be
listed. Wait for normal completion without `error` events, then resume with the
same paths and the cursor, omitting `start`. Repeating `start=end` could
skip an intervening append. A delayed line from an earlier case can still
arrive, so the framework must decide which case produced it.

The agent looks at the files four times a second while a client follows
them. Everything it cannot tell is listed in
[ADR 0033](adr/0033-following-files.md).

## Startup notification (sent by the agent)
`POST <configured URL>` once per agent start, retried until delivered.
```json
{
  "hostname": "sut-042",
  "addresses": ["10.0.0.42"],
  "port": 8443,
  "agent_version": "1.5.0",
  "os": "linux",
  "arch": "amd64",
  "boot_id": "c1d2...",
  "boot_mode": "normal",
  "start_reason": "boot",
  "started_at": "2026-12-06T10:00:00Z",
  "developer_mode": false,
  "certificate_sha256": "5b0e...",
  "interrupted_processes": ["01JEF3K8Q2..."],
  "last_update": {"from": "1.4.0", "to": "1.5.0", "result": "ok"},
  "startup_command": {"exit_code": 0, "timed_out": false, "duration_seconds": 2.1,
                      "output": "...", "output_truncated": false}
}
```
`start_reason` is `boot`, `restart` or `update`. `boot_mode` is `normal`,
`safe` or `recovery`.
