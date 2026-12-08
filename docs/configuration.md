# Configuration

How the agent is started and what its configuration file holds. The decisions
behind this are in [ADR 0019](adr/0019-configuration.md); this document is the
reference for the settings that exist today. Later milestones add settings
together with the features that need them.

## Starting the agent
```
remote-agent serve --config <path> [--dev]
```

- `--config <path>` names the configuration file. There is no default
  location and no search path, so whatever starts the agent decides which
  configuration it uses.
- `--dev` turns on developer mode. Nothing in the file can turn it on, so a
  provisioned file cannot switch security off, and developer mode is visible
  in the agent's command line.
- Environment variables are not read. Every process the agent starts would
  inherit them.

Exit codes:

| Code | Meaning |
|---|---|
| 0 | The agent stopped because it was asked to, or only printed help. |
| 1 | The agent could not start, or stopped with an error. The reason is on stderr. |
| 2 | The command line was wrong. |

Outside developer mode the agent starts only when mutual TLS is completely
configured (SEC-8). Mutual TLS arrives in a later milestone, so for now the
agent starts only with `--dev`.

The binary has a second command, which the agent runs itself:
```
remote-agent runner --process-dir <path>
```
It is the runner of one tracked process
([ADR 0009](adr/0009-per-process-runner.md)). It reads the request from the
process directory, starts the command, waits for it and records the outcome
there. It also stops the command: at its deadline, and when the agent asks
it to. It reads no configuration file. It is not meant to be started by hand,
and its command line can change with any version. The agent starts runners
from the same binary file it runs from, so that file must stay in place while
the agent serves.

## The file
One JSON object in UTF-8. JSON has no comments, so the settings are explained
here instead.

```json
{
  "listen": "127.0.0.1:8443",
  "state_dir": "state",
  "log": {
    "level": "info",
    "max_file_mb": 10,
    "max_files": 10
  },
  "processes": {
    "max_age_seconds": 2592000
  },
  "connections": {
    "idle_timeout_seconds": 120,
    "stall_timeout_seconds": 60,
    "max_open": 256
  }
}
```

A relative path is resolved against the directory that holds the file, not
against the working directory. With the file above at
`/mnt/agent/config/agent.json`, the state location is
`/mnt/agent/config/state`. The same volume can be mounted at a different path
in each environment that boots from it, and relative paths keep working in
all of them. An environment that needs different settings gets its own file.

### Settings

| Setting | Meaning | Default |
|---|---|---|
| `listen` | Address and port to serve on | `:8443`, every interface. In developer mode `127.0.0.1:8443`. |
| `state_dir` | The state location: the agent's log, the records and captured output of processes, and its other files ([ADR 0010](adr/0010-storage-layout.md)) | None; it is required. In developer mode, `remote-agent-dev` under the operating system's temporary directory. |
| `log.level` | The lowest level that is logged: `debug`, `info`, `warn` or `error` | `info` |
| `log.max_file_mb` | Size in megabytes at which a new log file is started. A whole number, at least 1. | `10` |
| `log.max_files` | Number of log files kept; the oldest are deleted, by the sequence number in their names. A whole number, at least 1. | `10` |
| `processes.max_age_seconds` | Age at which the agent removes a finished process by itself. A whole number of seconds from 0 to 9223372036; 0 means never. | `2592000`, 30 days |
| `connections.idle_timeout_seconds` | Time after which the agent closes a connection that has no request in progress. A whole number of seconds from 1 to 86400. | `120` |
| `connections.stall_timeout_seconds` | Time for which a transfer may stand still before the agent ends it. A whole number of seconds from 1 to 86400. | `60` |
| `connections.max_open` | Number of connections that the agent has open at a time. Further ones wait. A whole number from 1 to 65536. | `256` |
| `boot_mode` | States the boot mode that the agent reports: `normal`, `safe` or `recovery` | Detected: `safe` on Windows in safe mode, otherwise `normal` |
| `developer.allow_non_loopback` | Lets a developer mode agent listen on an address that other machines can reach | `false` |
| `developer.boot_id` | Replaces the boot identity that the agent reads from the operating system | None |

**`listen`** has the form `address:port`.
- The address is an IP address, or empty for every interface:
  `127.0.0.1:8443`, `[::1]:8443`, `:8443`.
- A host name is not accepted, `localhost` included. The loopback rule of
  developer mode must not depend on what a resolver answers.
- `0.0.0.0` means every interface, the same as an empty address. Where the
  system has IPv6, that includes IPv6.
- Port 0 lets the operating system choose a free port. The agent writes the
  port it got to `listen.json`, described below.

**`state_dir`** is created if it does not exist. The agent creates
directories and files there with access for its own account and group only,
where the file system has such permissions.
- Captured output is stored here until the process is removed, so the
  location needs room for the output of every process that is kept.
- The location must be on a file system with file locks, which every local
  file system has. The agent tells by a lock whether the runner of a process
  is alive ([ADR 0029](adr/0029-runner-lock-and-control-files.md)).
- On Windows a script is run by the command interpreter from a file under
  this location, and the interpreter reads `%` in a path as the start of a
  variable. Choose a path without `%`
  ([ADR 0026](adr/0026-script-files.md)).

**`log`** is described in [ADR 0020](adr/0020-agent-log.md). Disk use is
bounded by `max_file_mb` times `max_files`.

**`processes.max_age_seconds`** is the backstop for a client that does not
remove its processes (OPS-6, [ADR 0030](adr/0030-removing-processes.md)).
- A finished process is removed, with its records and its captured output,
  once the system clock is further past the time it finished than the limit.
  A process that has not finished is never removed.
- The agent checks when it starts and then at intervals of a tenth of the
  limit, at least every second and at most every hour.
- The age is measured by the system clock. A clock that jumps forward makes
  the agent remove processes early. Where the clock cannot be trusted, set
  the limit to 0 and let the client remove what it has read.

**`connections`** limits what a client that hangs, or that has lost its
network, can hold on to ([ADR 0035](adr/0035-limits-on-connections.md)).
- `idle_timeout_seconds` is about a connection between two requests. A
  client that keeps connections for reuse should close an idle one sooner
  than the agent does, or be ready to send a request again.
- `stall_timeout_seconds` is about a request body that the agent is reading
  and a response that it is sending. It is not a limit on how long a
  transfer may take: it starts again whenever bytes move. Raise it for a
  link on which a transfer can stand still for a minute and then go on.
- Neither limits a request that waits for a process or a follow that has
  nothing to deliver.
- `max_open` counts every connection from the moment the agent accepts it
  until it is closed. At the limit a new connection is not refused: it
  waits in the queue of the operating system until another one is closed,
  and its request is answered later. The agent writes a warning with the
  field `max_open` to its log when it reaches the limit, and no more than
  one a minute while it stays there. A wait and a follow each hold a
  connection for as long as they last, so the value must be well above the
  number of them that the clients keep at a time.
- Neither can be turned off. The largest value is a day.

**`boot_mode`** is for an environment that the agent cannot recognize by
itself. A recovery environment has a configuration file of its own, and that
file says `"boot_mode": "recovery"`
([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)). The value is reported
by `GET /v1/agent` and changes nothing else.

**`developer`** is allowed only together with `--dev`. A file that contains
it stops an agent that was started without `--dev`.

**`developer.boot_id`** makes a restart of the agent look like a restart of
the system, for tests: an agent that starts with another value than the one
before reports the processes that have no runner as interrupted by a reboot.
The value is any text that is not empty, and is reported as it is. A process
whose runner is alive is kept whatever the value says.

### Mistakes in the file
- An invalid value stops the agent from starting. The message on stderr names
  the setting, for example `log.level: "loud" must be one of "debug", "info",
  "warn" or "error"`. `null` is an invalid value for every setting.
- A setting the agent does not know is logged as a warning and otherwise
  ignored. A file written for a newer agent therefore still starts an older
  one, which the fallback after a failed update depends on. Names are matched
  exactly, including upper and lower case, so `Listen` is an unknown setting
  and not `listen`.
- A mistyped name is safe for security settings: they fail closed. A mistyped
  TLS setting leaves mutual TLS incomplete, and the agent refuses to start.
- A UTF-8 byte order mark at the start of the file is accepted.

## Developer mode
`remote-agent serve --dev` runs with no setup. In developer mode:
- authentication and encryption are off, and the agent says so in its log
  and in `GET /v1/agent`;
- `--config` is optional, and `listen` and `state_dir` have the defaults
  shown above;
- the agent refuses a `listen` address that is not a loopback address, unless
  `developer.allow_non_loopback` is `true`;
- on a loopback address, the agent answers only a request whose `Host`
  header names a loopback address or `localhost`, with any port. A web page
  that points its own host name at the loopback address is refused that way
  ([ADR 0034](adr/0034-requests-from-a-browser.md));
- every log line also goes to stderr.

A developer mode file that listens on every interface:
```json
{
  "listen": ":8443",
  "state_dir": "state",
  "developer": {
    "allow_non_loopback": true
  }
}
```
Anyone who can reach that port can use the agent without credentials. The
agent then answers whatever the `Host` header names, because other machines
address it by names it does not know.

## What the agent writes
In the state location:
```
agent/
  listen.json        where this agent is serving
  log/               the agent's own log, JSON lines
processes/
  <process ID>/      one directory per process that was started
    request.json     what was asked for
    script.sh|.bat   the command text, when it was given as a script
    runner.lock      locked by the runner for as long as it lives; empty
    runner.ndjson    what happened: one JSON line each when the command started, when a stop began, when the rest was killed and when it ended
    runner.log       what the runner printed about its own problems; normally empty
    control/
      stop.json      the request to stop the process, when there was one
    verdict.json     the outcome, only when the runner could not record one
    stdout.log       captured stdout
    stderr.log       captured stderr
  <process ID>.removing/   a process that is being removed
```

`listen.json` is written once the agent accepts connections
([ADR 0022](adr/0022-acceptance-harness.md)):
```json
{"address": "127.0.0.1:50123", "pid": 4312, "started_at": "2026-12-07T10:15:00.123Z"}
```
Whatever started an agent on port 0 reads the port from this file. The file
stays when the agent stops, and the next agent replaces it; the process ID
and the start time tell a reader whether it describes a running agent.

Log files are named `agent-<start time>-<sequence>.log`, for example
`agent-20261207T101500Z-000001.log`. The sequence number does not begin
again at an agent start: every new file gets one more than the highest in
the directory. Sort the files by that number to read them in the order they
were written. The start time comes from the clock of the machine, which can
be wrong or set back, so it says when the agent believed it started and not
where the file belongs in the order
([ADR 0020](adr/0020-agent-log.md)). Each line is one JSON object with `time`
(RFC 3339, UTC), `level` (`DEBUG`, `INFO`, `WARN` or `ERROR`) and `msg`:
```json
{"time":"2026-12-07T10:15:00.124Z","level":"INFO","msg":"serving","address":"127.0.0.1:50123"}
```
The file naming and these three fields are part of the contract. The wording
of individual messages is not.

### Process directories
A process directory is named after the process ID that the API reports. The
agent and the runner are the only writers of the records, and the process
itself writes the two output files
([ADR 0005](adr/0005-processes-write-output-directly-to-files.md)).

- `stdout.log` and `stderr.log` hold exactly the bytes the process wrote, and
  can be read on the machine while the process runs. Each exists only when
  that stream is captured in a file of its own: with `"stderr": "stdout"`
  both streams are in `stdout.log`, and a discarded stream has no file.
- The script file holds the text of the start request in UTF-8. On Windows
  its line ends are a carriage return and a line feed
  ([ADR 0026](adr/0026-script-files.md)).
- `request.json`, `runner.ndjson`, `control/stop.json` and `verdict.json` are
  read through the API (`GET /v1/processes/{id}`). Their content is a
  contract between versions of the agent, not with other programs: read a
  process through the API.
- `runner.lock` has no content. The runner holds an operating system lock on
  it until it exits, and the lock, not the file, is what tells an agent that
  the runner is alive.
- A process is removed by renaming its directory to `<process ID>.removing`
  and removing that. Such a directory is no process. One that stays behind
  is left from a removal that was cut short, and the agent removes it when
  it starts or next checks the age limit.
- A file named like a record with `.tmp-<number>-<number>` appended is that
  record while it is being written: the process ID of the writer and a
  number of its own for each write. One that stays behind is left from an
  agent that died while writing it.

### Outside the state location
The agent writes outside the state location only what a client asks it to:
the files and directories of file requests, at the paths the client names.

While a file is uploaded, its content is in a file in the same directory
named `.<name>.upload-<random>`. The agent renames it to the path when the
upload is complete and removes it when the upload fails. One that stays
behind is left from an agent that was killed during the upload; nothing
removes it ([ADR 0032](adr/0032-file-access.md)).

Following files writes nothing. What a client has received is recorded in
the cursor that the client holds ([ADR 0033](adr/0033-following-files.md)).
