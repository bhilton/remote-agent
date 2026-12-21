# Architecture

> **Draft for review.** Nothing here is decided until it moves into an ADR.
> Decisions already made are linked.

## 1. One binary, three roles
| Role | Started by | Lives for | Job |
|---|---|---|---|
| **agent** | the host's startup mechanism, or the Windows launcher | until stopped | Serves the API, reads state from disk, reads, writes and follows files, sends the startup notification |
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
| `interrupted` | The system rebooted, or the runner was lost. The command may or may not have been started. | no |
| `start_failed` | The command could not be started, so it did not run | no |

Starting a process:
1. The agent assigns an ID, writes the request to disk and flushes it
   ([ADR 0027](adr/0027-start-requests.md)).
2. The agent starts a runner, detached from the agent's own lifetime
   ([ADR 0025](adr/0025-detaching-the-runner.md)), and answers the client.
3. The runner takes the runner lock, opens the output files, starts the
   command and records its process ID and start time.
4. The runner waits. When the command exits, the runner stops any processes
   the command left behind, unless told to keep them. It then records the
   outcome and exits too.
5. The agent, which waits for each runner it started, answers the clients
   that wait for the process ([ADR 0028](adr/0028-output-by-offset.md)). If
   the runner ended without recording an outcome, the agent records one in
   `verdict.json` ([ADR 0029](adr/0029-runner-lock-and-control-files.md)).

## 3. State on disk
State lives on the operating system volume by default
([ADR 0010](adr/0010-storage-layout.md)).

```
state/
  processes/
    <process-id>/
      request.json     written once by the agent
      script.sh|.bat   the command text when given as a script, written once by the agent
      runner.lock      locked by the runner for as long as it lives
      runner.ndjson    appended by the runner: started, stopping, killed, finished
      runner.log       what the runner printed about its own problems; normally empty
      control/         requests from the agent to the runner, one file each
      verdict.json     written by the agent only when the runner could not finish
      stdout.log       written directly by the process
      stderr.log       written directly by the process
  agent/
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
  looks for it four times a second. This needs no socket, works on every
  platform and survives an agent restart
  ([ADR 0029](adr/0029-runner-lock-and-control-files.md)).
- Every record carries a format version. Runners and agents of different
  versions must read each other's records
  ([ADR 0009](adr/0009-per-process-runner.md)).

## 4. Agent startup
1. Read the boot identity of this boot
   ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)).
2. For every process without an outcome, try to take its runner lock
   ([ADR 0029](adr/0029-runner-lock-and-control-files.md)):
   - the lock is held: the runner is alive, and the process is picked up;
   - the lock is free and the request record names another boot: write
     `verdict.json` with `interrupted` (reason: reboot);
   - the lock is free, same boot: write `verdict.json` with `interrupted`
     (reason: runner lost), whether or not a start is on record. The runner
     records the start after it starts the command, so a missing record
     does not show that the command did not run.
3. Apply the age limit to old finished processes (OPS-6,
   [ADR 0030](adr/0030-removing-processes.md)).
4. Start serving, then write `listen.json`.
5. Run the startup command, then send the startup notification, retrying
   until it is delivered (CONN-2, CONN-3).

Steps 1 to 4 are built. The request record of a process holds the boot
identity of the boot it was accepted in, so the agent needs no record of its
own previous start. Step 2 is repeated whenever the agent reads a process
that it did not start itself, because a runner can be lost at any time.

Resuming from hibernation is not a new boot, so processes that survived it
are picked up.

## 5. Stopping a process
See [ADR 0014](adr/0014-stopping-a-process.md).

The runner enforces deadlines by itself, so a deadline still applies while the
agent is down.

A stop request and the deadline are about the command. Once the command has
ended by itself, the runner looks for neither: what the command left behind
is already being stopped, with the same grace period. The agent reports a
stop request from the request it recorded, whether or not a runner took it
up ([ADR 0031](adr/0031-stop-deadline-and-leftover-contract.md)).

## 6. Following logs
See [ADR 0033](adr/0033-following-files.md).

- Process output and other log files are read and followed with the same
  parameters ([ADR 0005](adr/0005-processes-write-output-directly-to-files.md),
  [ADR 0032](adr/0032-file-access.md)).
- While a client follows, the agent looks at the files at a fixed interval:
  four times a second for a request that follows several files, ten times a
  second for a single file or captured output. It uses no operating system
  file notifications. It does no work while nobody follows.
- A follow request names files or patterns. Files that do not exist yet are
  picked up when they appear (LOG-4).
- A file is tracked by its identity on disk, not its name, and the agent
  keeps it open. A rotated file is therefore read to its end, also when its
  name already belongs to the new file. A failed read is reported once and
  retried on the next pass unless the file is ending after rotation or
  removal, in which case the agent gives it up.
- Every read of a followed file begins at the last bytes that were
  delivered and compares them with what the file holds there. A file that
  differs was emptied and written again, which its size need not show; the
  client is told, and the file is delivered from its start.
- On Windows the agent opens every file it holds so that the owner of the
  file can still rename and remove it.
- The response carries a cursor after each group of events. After an
  interruption the client sends the last cursor it has and receives what
  came after it, once. The cursor holds the position in every file, and the
  agent keeps no per-client state (LOG-3).
- If a file that the cursor knew cannot be found any more, the response says
  so rather than skipping silently.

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
only after the selected release reports readiness. Check for idle before
handover and keep command admission closed until the switch commits or
fallback restores the original release (ADR 0013).

## 8. To validate in a prototype
- Detaching runners from the agent on Windows 10 and when the operating
  system stops the agent (Q47). Killing the agent, console events and job
  objects are measured ([ADR 0025](adr/0025-detaching-the-runner.md)).
- Stopping on Windows is measured on a hosted machine
  ([ADR 0014](adr/0014-stopping-a-process.md)). Still to confirm on a real
  one: Windows 10 itself and programs with windows in a desktop session
  (Q52).
- Handing the listening port from the old agent to the new one during an
  update.
- The fixed entry path on a volume without symbolic links.
- Following on Windows 10 itself: whether a file that was removed while the
  agent holds it keeps its name until the agent closes it
  ([ADR 0033](adr/0033-following-files.md), Q54).
- The boot identity source on Windows is measured on a hosted machine
  ([ADR 0023](adr/0023-boot-identity-and-boot-mode.md)). Still to confirm on
  a real one: a standard user, hibernation and fast startup (Q52).
