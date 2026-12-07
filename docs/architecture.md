# Architecture

> **Draft for review.** Nothing here is decided until it moves into an ADR.
> Decisions already made are linked.

## 1. One binary, three roles
| Role | Started by | Lives for | Job |
|---|---|---|---|
| **agent** | the host's startup mechanism, or the Windows launcher | until stopped | Serves the API, reads state from disk, follows files, sends the startup notification |
| **runner** | the agent, one per tracked process | the life of that process | Starts the command, waits for it, enforces the deadline, stops it, records the outcome ([ADR 0009](adr/0009-per-process-runner.md)) |
| **self-check** | the agent, during an update | a few seconds | Proves that a new version can run on this machine |

The Windows launcher is a separate small binary
([ADR 0006](adr/0006-windows-session-launcher-is-optional-component.md)).

## 2. Process lifecycle
States: `accepted` → `running` → `finished`.

A finished process has one outcome:

| Outcome | Meaning | Exit status known |
|---|---|---|
| `exited` | Ended by itself | yes |
| `stopped` | Stopped at a client's request | yes, if it exited within the grace period |
| `timed_out` | Passed its deadline and was stopped | yes, if it exited within the grace period |
| `interrupted` | The system rebooted, or the runner was lost | no |
| `start_failed` | The command could not be started | no |

Starting a process:
1. The agent assigns an ID, writes the request to disk and flushes it
   ([ADR 0027](adr/0027-start-requests.md)).
2. The agent starts a runner, detached from the agent's own lifetime
   ([ADR 0025](adr/0025-detaching-the-runner.md)), and answers the client.
3. The runner opens the output files, starts the command and records its
   process ID and start time.
4. The runner waits. When the command exits, the runner stops any processes
   the command left behind, unless told to keep them. It then records the
   outcome and exits too.
5. The agent, which waits for each runner it started, answers the clients
   that wait for the process ([ADR 0028](adr/0028-output-by-offset.md)). If
   the runner ended without recording an outcome, the agent records
   `interrupted` in `verdict.json`.

## 3. State on disk
State lives on the operating system volume by default
([ADR 0010](adr/0010-storage-layout.md)).

```
state/
  processes/
    <process-id>/
      request.json     written once by the agent
      script.sh|.bat   the command text when given as a script, written once by the agent
      runner.ndjson    appended by the runner: started, stop received, finished
      runner.log       what the runner printed about its own problems; normally empty
      control/         requests from the agent to the runner, one file each
      verdict.json     written by the agent only when the runner could not finish
      stdout.log       written directly by the process
      stderr.log       written directly by the process
  agent/
    last-start.json    boot identity and time of the previous agent start
    listen.json        address, process ID and start time of the serving agent
    updates.ndjson     history of update attempts
    log/               the agent's own log, one or more files per agent start
```

`listen.json` is described in [ADR 0022](adr/0022-acceptance-harness.md) and
the log in [ADR 0020](adr/0020-agent-log.md).

Rules:
- Each file has exactly one writer.
- `request.json` and every line of `runner.ndjson` are flushed to disk when
  written. These are a handful of small writes per process.
- Output files are never flushed by the agent
  ([ADR 0004](adr/0004-evidence-is-best-effort-on-disk.md)).
- The agent asks a runner to act by creating a file in `control/`. The runner
  watches that directory. This needs no socket, works on every platform and
  survives an agent restart.
- Every record carries a format version. Runners and agents of different
  versions must read each other's records
  ([ADR 0009](adr/0009-per-process-runner.md)).

## 4. Agent startup
1. Read the boot identity of this boot
   ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)) and compare it with
   `last-start.json`.
2. For every process without a finished outcome:
   - started in an earlier boot: write `verdict.json` with `interrupted`
     (reason: reboot);
   - started in this boot and its runner is alive: nothing to do, it is
     picked up;
   - started in this boot and its runner is gone: write `verdict.json` with
     `interrupted` (reason: runner lost).
3. Apply the age limit to old finished processes (OPS-6).
4. Start serving, then write `listen.json`.
5. Run the startup command, then send the startup notification, retrying
   until it is delivered (CONN-2, CONN-3).

A process is identified by process ID plus start time, because process IDs
are reused. Resuming from hibernation is not a new boot, so processes that
survived it are picked up.

## 5. Stopping a process
See [ADR 0014](adr/0014-stopping-a-process.md) (proposed).

The runner enforces deadlines by itself, so a deadline still applies while the
agent is down.

## 6. Following logs
- Process output and other log files are followed in the same way
  ([ADR 0005](adr/0005-processes-write-output-directly-to-files.md)).
- The agent learns about changes from operating system file notifications,
  with periodic checks as a fallback. It does no work while nothing changes.
- A follow request names files or glob patterns. Files that do not exist yet
  are picked up when they appear (LOG-4).
- A file is tracked by its identity on disk, not its name, so a rotated file
  is read to its end before the new file with the same name is started.
- The stream carries a cursor. After an interruption the client sends the last
  cursor it saw and the stream continues from there. The agent keeps no
  per-client state (LOG-3).
- If a file was removed before all of it was sent, the stream says so rather
  than skipping silently.

## 7. Self-update
See [ADR 0013](adr/0013-self-update.md).

```
bin/
  entry             fixed path used by the host's startup mechanism
  current           small text file naming the current version
  versions/
    1.4.0/agent
    1.5.0/agent
```

The fixed entry starts the version named in `current`. `current` is changed
only after a new version has reported that it is serving.

## 8. To validate in a prototype
- Detaching runners from the agent on Windows 10 and when the operating
  system stops the agent (Q47). Killing the agent, console events and job
  objects are measured ([ADR 0025](adr/0025-detaching-the-runner.md)).
- Sending a graceful stop on Windows from a runner with no visible console.
- Handing the listening port from the old agent to the new one during an
  update.
- The fixed entry path on a volume without symbolic links.
- File notifications on every supported file system.
- The boot identity source on Windows (Q45).
