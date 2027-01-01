# How the agent supervises a command

A controller can lose its connection just after a test starts. The agent
can even restart while the test runs. The command can continue because
a separate **runner** supervises it, and the next agent can read the
same process records. A reboot ends execution. Recovery then depends on
which records survived.

## Responsibilities and identity

The [system overview](../README.md#how-it-works) shows the controller and
target. The controller assigns work, keeps the job record and decides
whether another execution is authorized. The target runs the same binary
for serving requests and supervising commands.

- **Serving agent.** Answers requests, admits commands, launches runners
  and reconciles their records. It holds `agent.lock` for its lifetime so
  only one agent owns a [state directory](adr/0049-state-ownership.md).
- **Runner.** Supervises one command, enforces its deadline and records
  what happened. It holds that process's `runner.lock` independently.
  [Detachment](adr/0025-detaching-the-runner.md) keeps the runner from
  inheriting the agent lock, so a replacement agent can take over.

The controller needs several identities to recover a lost reply.

| Identity | What it establishes | Limit |
| --- | --- | --- |
| Target assignment | Which machine the scheduler assigned to the job | A shared certificate issuer or reused address can lead to another machine. |
| `boot_id` | An operating system boot, when available | A service restart or resume from hibernation can leave it unchanged. |
| `instance_id` | One serving agent lifetime | Restarting the agent changes it even on the same boot. |
| `request_id` | The controller's intended submission | Duplicate detection depends on retaining the request. Anonymous starts have no such protection. |
| Process `id` | The agent's record of an accepted command | This ID belongs to the retained history. The OS can reuse a numeric PID. |

Verify the assignment independently and keep it stable through recovery.
Every trusted client can act with the agent account's privileges. The
framework coordinates [parallel tasks and device access](../python/README.md#manage-deadlines-and-parallel-tasks).

## Command lifetime

For new work, the controller inspects the assigned agent and binds the
request to that [serving instance](adr/0053-serving-instance-identity.md).
After validation the agent resolves unambiguous retained request IDs
first. Matching content identifies the existing process even after an
agent restart. Conflicting content cannot start a second command.

New execution requires a complete request index, the expected instance
and available containment. On Linux the agent also checks for abandoned
command cgroups at admission. A refusal covers only that attempt.
**A replay can be the first execution** if the
original request never arrived. Removal or expiry can also free an ID
while the original agent is still serving. Keep the original instance
on replay. If authorization has expired, [observe without submitting](../python/README.md#recover-a-lost-response).

The agent publishes the request on disk before launching a runner.
The diagram follows a command that starts successfully. It assumes
readable retained state and a runner that survives an agent restart.

```mermaid
flowchart TD
    A[Agent records request] --> B[Runner starts command]
    B --> C{What happens next?}
    C -->|Normal exit| F[Runner records outcome]
    C -->|Connection lost| D[Runner continues supervision]
    C -->|Agent restarts| E[New agent finds live runner]
    E --> D
    D -->|Command ends| F
    C -->|Device reboots| G[Execution ends]
    G --> H{Final outcome on disk?}
    H -->|Yes| I[Preserve outcome]
    H -->|No| J[Record interruption]
    F -->|Later reboot| H
```

A process can go from `accepted` directly to `finished`. For example,
launch can fail or a stop can take effect before the command starts.
A recorded `start_failed` establishes that the command did not run.
A missing start record cannot establish that. The runner starts the
command **before** recording the start, so even an `accepted` record can
belong to a command that ran.

### Stopping and cleanup

The agent records a stop request in the process directory. The runner
polls for it and enforces the command deadline even while the agent is
down. The first stop request stands. The runner allows a grace period
before forcing termination of remaining tracked processes.

A stop can race a natural exit. If the command already ended by itself,
a recorded stop leaves the outcome `exited` and the grace period for
leftover children unchanged. Read the [outcome](adr/0031-stop-deadline-and-leftover-contract.md)
to distinguish a natural exit, a client stop (`stopped`) and a deadline
(`timed_out`).

Containment determines which descendants the runner can reach. Windows
uses a job object. Linux normally uses a delegated cgroup v2 subtree per
command. A child can escape a process group by changing groups, so Linux
never silently falls back to that weaker mechanism. Process groups are
the default on macOS and in Linux developer mode. See
[containment selection](adr/0051-linux-command-containment.md).

On Windows the runner holds the only handle to the command's job.
With `leftover_children: stop`, Windows terminates job members when
the last handle closes, even if the runner crashes. This protection
starts at command creation, before the first thread runs. With `keep`,
closing the job leaves members intact so helpers can survive ordinary
exit. Neither policy changes explicit stops or deadlines. An interrupted
outcome cannot confirm cleanup ([ADR 0014](adr/0014-stopping-a-process.md)).

On Linux, cgroup ownership is recorded before placement and can outlive
process history. A finished command can still have `cleanup: unconfirmed`.
With `leftover_children: keep`, a verified release after ordinary exit can
leave helpers alive even after history removal. The agent blocks new
commands when abandoned cgroup work may remain. Healthy concurrent commands and
intentionally released helpers can coexist with readiness. The framework
must still establish exclusive access before reusing a workspace.
See [cleanup and recovery](adr/0052-linux-cgroup-recovery.md).

## Restart and recovery

The [process records](configuration.md#process-directories) are authoritative.
The agent keeps a request index and coordinates launches and recovery in
memory. Before serving, it checks containment, rebuilds the index, examines
unfinished processes, checks outstanding cgroup ownership and applies
retention to eligible history.

A deliberately anonymous request is valid. If the agent cannot tell
whether a retained request was anonymous or cannot recover its ID
unambiguously, it blocks new commands until
[repair and restart](operations.md#incomplete-request-recovery). Diagnostics,
unambiguous repeat resolution and management of readable processes remain
available. A readable request can reserve its ID even if the rest of the
process cannot be loaded.

The agent watches runners it launched. At startup and when reading an
unfinished process inherited from another agent, it uses the
[runner lock](adr/0029-runner-lock-and-control-files.md) to decide what
it can record.

1. Preserve a final outcome already on disk. A reboot cannot turn a
   recorded exit into an interruption.
2. If the runner holds the lock, continue observing it even if a boot
   observation appears inconsistent. A failure to open or check the lock
   leaves liveness uncertain.
3. If the agent acquires the lock, reread the records under that lock.
   The runner may have finished since the first read. If the process
   remains unfinished, record `interrupted`. A delayed runner checks for
   this verdict under the same lock and cannot launch the command afterward.

Two known, different boot IDs support the reason `reboot`. With equal
or unavailable boot IDs the agent reports `runner_lost` for a missing
runner. A command can outlive a lost runner. Interruption leaves its
effects uncertain. The agent never restarts the command automatically.
A [rescue environment](recovery.md) with separate state cannot resolve
the original request from its own history.

In Ubuntu ARM64 tests, a [forced reboot](experiments/2026-12-ubuntu-rel2.md)
left an interruption with reason `reboot`. During an
[orderly reboot](experiments/2026-12-ubuntu-graceful.md) the runner recorded
`exited` with code 143 before shutdown. The exit code alone cannot tell
the controller what caused the exit.

## Evidence and observation

The runner synchronously flushes journal events, including the outcome.
A reader can see a complete entry before its flush returns, and the flush
can fail. An observed result can therefore be lost to a power failure.
The command writes captured output directly to files. Output and diagnostic
logs are [best effort](adr/0004-evidence-is-best-effort-on-disk.md).
A [full volume](experiments/2026-12-ubuntu-full-state.md#measurement) can
lose bytes even when the exit code survives. Save the outcome and evidence
independently on the controller.

| Live observation | Resume from | When the stream ends |
| --- | --- | --- |
| Captured stdout or stderr | Payload bytes saved for that process and stream | Normally after the process finishes and the agent sends through the file end it observes. |
| A single file with `follow=true` | Byte offset after checking the file still matches | No normal end. Detected truncation, replacement or removal breaks the stream. |
| Multiple files or patterns via `/v1/follow` | Opaque cursor saved with each event batch | Continuous following has no normal end. A finite collection can drain the available events. |

The agent polls while a client follows. For multi-file observation it
tracks open files by identity through rotation. A file that comes and
goes between checks can escape observation. Comparing up to the last 256
delivered bytes can reveal a rewrite but cannot detect every earlier
edit. The controller records gaps and saves each cursor with the data
it retained. See [observation limits](adr/0033-following-files.md) and
[Python collection recipes](../python/README.md#choose-an-evidence-collection-method).

The [Windows launcher](plan.md#remaining-machine-and-launcher-work),
[self-update](plan.md#m8-self-update) and [startup notification](plan.md#m9-startup-notification)
are planned work.
