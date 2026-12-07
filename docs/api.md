# API v1

> **Draft for review.** This shows the shape of the whole API, including the
> parts that are not built yet. For the endpoints that exist,
> [`api/openapi.yaml`](../api/openapi.yaml) is the reference, and the
> acceptance suite checks every response against it
> ([ADR 0012](adr/0012-http-api.md), [ADR 0022](adr/0022-acceptance-harness.md)).
> Implemented so far: `GET /v1/agent`.

## Conventions
- Base path `/v1`. Mutual TLS, except in developer mode.
- Control bodies are JSON in UTF-8. Times are RFC 3339 in UTC.
- File paths are absolute native paths passed in the `path` query parameter.
- Errors use the HTTP status plus
  `{"error": {"code": "not_found", "message": "..."}}`. `code` is a stable
  identifier that a client can test for, and codes are only ever added.
  `message` is for people, and its wording can change.
- Error codes so far:

  | Status | Code | Meaning |
  |---|---|---|
  | 404 | `not_found` | No endpoint has this path. |
  | 405 | `method_not_allowed` | The endpoint does not support the method. The `Allow` header lists the ones it does. |
  | 500 | `internal` | The agent failed to produce the response. |

- A path is matched exactly as written. One with a doubled or trailing slash
  is `not_found`; the agent never redirects.
- Within `/v1`, fields and endpoints are only ever added. This binds from the
  first release ([ADR 0021](adr/0021-repository-layout-and-client.md)).

## Agent
| Request | Purpose |
|---|---|
| `GET /v1/agent` | Version, operating system, architecture, start time, developer mode. Boot identity and boot mode are added in M2 ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)), and the result of the last update in M5. |
| `GET /v1/agent/versions` | Installed versions, which is current, which is the fallback |
| `PUT /v1/agent/versions/{version}?sha256=...` | Upload a version. The body is the binary. |
| `DELETE /v1/agent/versions/{version}` | Remove a version that is not in use |
| `POST /v1/agent/update` | Switch to an uploaded version, now or when idle |

Agent description:
```json
{
  "version": "1.5.0",
  "os": "linux",
  "arch": "amd64",
  "started_at": "2026-12-07T10:15:00.123Z",
  "developer_mode": false
}
```
- `os` is `linux`, `windows` or `darwin`. `arch` is `amd64` or `arm64`.
- `started_at` is when this agent process started. It changes when the agent
  restarts, and `state/agent/listen.json` holds the same value.

## Processes
| Request | Purpose |
|---|---|
| `POST /v1/processes` | Start a process |
| `GET /v1/processes` | List processes, optionally filtered by state or label |
| `GET /v1/processes/{id}` | One process record. With `wait=finished&timeout=60` the request stays open until the process finishes or the timeout passes. |
| `POST /v1/processes/{id}/stop` | Interrupt: graceful request, then forced kill |
| `DELETE /v1/processes/{id}` | Remove the record and captured output of a finished process |
| `GET /v1/processes/{id}/stdout` | Captured stdout as bytes. Same options as file content. |
| `GET /v1/processes/{id}/stderr` | Captured stderr as bytes |

Waiting for completion
([ADR 0016](adr/0016-waiting-for-completion.md)):
- `GET /v1/processes/{id}?wait=finished&timeout=60` answers as soon as the
  process finishes, and within one second of it.
- If the timeout passes first, the answer is the current record with
  `"state": "running"`. The client asks again.
- The answer is always the current state read from disk, so a client that
  reconnects after any failure cannot miss the completion.
- A wait that does not answer by its timeout means the agent is unreachable.

Start request:
```json
{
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
- `request_id` makes the request safe to repeat. If the client did not see the
  response and sends the same request again, it gets the process that was
  already started.
- The command is given in one of two forms
  ([ADR 0017](adr/0017-commands-as-script-or-argument-list.md)):
  - `argv`: an argument list, run directly with no shell.
  - `script`: shell text, passed through unparsed. The agent writes it to a
    script file and runs it with the platform's shell (`cmd.exe` on Windows,
    `bash` elsewhere). An optional `interpreter` names a different one.
- The exit code of a script is whatever the shell returns.
- `leftover_children` is `stop` (the default) or `keep`. It says what happens
  to processes the command started that are still running when it exits
  ([ADR 0018](adr/0018-leftover-child-processes.md)).
- `capture` values are `file`, `discard`, or for stderr `stdout` to keep both
  in one ordered file.
- `labels` are stored and returned unchanged, for the client's own use.

Start request with a script:
```json
{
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
  "exit_code": 143,
  "stop": {"reason": "timeout", "requested_at": "2026-12-08T10:00:00Z", "forced": false},
  "accepted_at": "2026-12-06T10:00:00Z",
  "started_at": "2026-12-06T10:00:00Z",
  "finished_at": "2026-12-08T10:00:04Z",
  "pid": 4312,
  "argv": ["/opt/tests/run", "--suite", "smoke"],
  "labels": {"task": "1234"},
  "leftover_children_stopped": 0,
  "stdout": {"size": 1048576}
}
```

## Files
| Request | Purpose |
|---|---|
| `GET /v1/files/content?path=` | Read bytes. Supports ranged requests, so a large download can resume. `follow=true` keeps the response open and sends bytes as they are appended. |
| `PUT /v1/files/content?path=` | Create or replace a file. Written to a temporary name and renamed, so a failed upload leaves no partial file. Optional `sha256=` is verified. |
| `GET /v1/files/stat?path=` | Type, size, modification time |
| `GET /v1/files/list?path=&recursive=&glob=` | Directory listing |
| `GET /v1/files/checksum?path=` | SHA-256 of a file, computed on request |
| `GET /v1/files/archive?path=` | A directory as one streamed archive |
| `POST /v1/files/mkdir` | Create a directory, with parents |
| `DELETE /v1/files?path=&recursive=` | Delete a file or a directory tree |

To pull a directory tree, a client either lists it recursively and reads each
file, where every read can resume, or requests the tree as one archive.

A followed read ends normally only when there is nothing more to come: for
process output, when the process has finished and every byte was sent. A
dropped connection ends the response abnormally, so the client can tell the
two apart.

## Following several files
`GET /v1/follow?path=<file or glob>&path=...&cursor=<token>`

The response is a sequence of frames. Each frame is one JSON line, followed by
the number of raw bytes given in `len`:
```
{"event":"found","file":1,"path":"/var/log/test/run.log","cursor":"..."}
{"event":"data","file":1,"offset":0,"len":4096,"cursor":"..."}
<4096 bytes>
{"event":"rotated","file":1,"cursor":"..."}
{"event":"found","file":2,"path":"/var/log/test/run.log","cursor":"..."}
```
Events: `found`, `data`, `rotated`, `truncated`, `removed`, `lost` (data was
removed before it could be sent). Content is never re-encoded, so binary logs
are safe and there is no size overhead.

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
