# 0027. A start request is recorded first, checked strictly and safe to repeat

- **Status:** accepted
- **Date:** 2026-12-07

## Context
`POST /v1/processes` starts a process ([ADR 0012](0012-http-api.md)). A client
can lose the answer to it, through a dropped connection or an agent restart,
and must then be able to find out whether the process exists without starting
it twice. The API only ever grows within `/v1`, so an agent will receive
requests written for a newer version. Process records must be on disk before
the process starts ([ADR 0003](0003-single-process-no-resume.md)), and a
runner, not the agent, starts the command
([ADR 0009](0009-per-process-runner.md)).

## Decision
**Process IDs.** The agent names a process with a ULID: 26 characters that
hold a time component and 80 random bits. IDs sort in the order the
processes were accepted, which is the order of a list. The ID is also the name
of the process directory. What the time part holds when the clock is behind
the newest ID is in [ADR 0039](0039-process-list-in-pages.md).

**Answering.** Without a wait the agent answers once the request is on
disk and the runner is started. That is normally before the command runs, and the
state in the answer is then `accepted`. A command that cannot be started is
not an error of the request: the process finishes with the outcome
`start_failed`. The same holds when the runner itself cannot be started.
If the agent cannot save that verdict, the request fails under ADR 0012.
The accepted request still reserves its ID.

A client can ask to wait and include captured output (ADR 0043). These
query options affect only the answer and are excluded from the comparison
on a repeat.

A Windows script whose working directory the shell cannot honor is a
launch failure ([ADR 0017](0017-commands-as-script-or-argument-list.md)).
The runner checks the effective directory after acceptance. No command
starts and no exit code is recorded. Keeping this check out of request
normalization lets a repeat recover the original process even when the
agent's working directory has changed.

**Repeating.** A request may carry a `request_id` chosen by the client.
New starts require a complete request index, a matching serving instance
([ADR 0053](0053-serving-instance-identity.md)) and available containment
([ADR 0051](0051-linux-command-containment.md)). Linux also requires
[cleanup readiness](0052-linux-cgroup-recovery.md). Apply these checks
only after handling unambiguous repeats and conflicts.

- When new starts are allowed, the first request with a `request_id`
  starts a process and is answered with status 201.
- A later request with the same unambiguous `request_id` and the same content starts
  nothing and is answered with status 200 and the process of the first
  request, as it is now. If the request record is readable but the process
  cannot be loaded, the answer is 500 `internal` with the read error.
  A matching repeat also checks an unfinished process for a lost runner
  (ADR 0029). If a full volume prevents writing the verdict, the answer
  is 500 `disk_full`. Check the fingerprint before attempting this write
  so a conflict can still be reported.
- A later request with the same unambiguous `request_id` and different content is refused
  with status 409 and the code `request_id_reused`.
- The `request_id` is part of the request record, so this also holds after an
  agent restart, for as long as the record exists. The agent reserves the
  ID from `request.json` before reading the journal, verdict or stop request.
  Comparing the stored fingerprint first lets it reject different content
  even when those other records are unreadable. A read failure cannot
  establish that the command never ran or that it needs a verdict (ADR 0029).
- When new starts are allowed, each valid request without a `request_id`
  starts a separate process.

**Strictness.** A field in the request body that the agent does not know is
refused with status 400 and the code `invalid_request`. So is a query
parameter that an endpoint does not know, on every endpoint.

**Defaults.** Both streams are captured to files. Without `cwd` the process
runs in the agent's working directory. `env` is added to the agent's
environment. The request body is limited to 16 MiB.

On Unix, derive `PWD` from a supplied `cwd` before applying `env` so
unrelated overrides cannot change the path a command sees. Clean the
absolute path lexically, preserving symlink names. An explicit `PWD`,
including an empty value, takes precedence. A shell or program may
change it after launch. Windows treats `PWD` like any other variable.

**Finding the program.** A program that `argv` names without a directory is
found as the standard library finds it: in the agent's `PATH`, and on
Windows with the agent's `PATHEXT`. The `PATH` that `env` sets is the one
the command runs with, and is not where the agent looks. A request that
names its program without a directory and whose `env` sets `PATH`, or
`PATHEXT` on Windows, is therefore refused with status 400 and the code
`invalid_request`, before it is recorded: nothing would tell the client
which of the two `PATH`s decided what runs. The message says to give the
program's full path or to use `script`. The names of the variables are
compared as the operating system compares them: without regard to case on
Windows, exactly elsewhere, where `Path` is another variable and is not
refused. A program named with a directory is not searched for, whatever
`env` sets. On Windows such a name may lack its extension, and the agent
then adds one from its own `PATHEXT`, also when `env` sets `PATHEXT`. A
script is not affected either: the shell looks its programs up in the
environment of the command, so a `PATH` in `env` decides what a script
finds. The runner finds `bash` in its own `PATH` on Unix
and uses the system directory for `cmd.exe` on Windows
([ADR 0026](0026-script-files.md)).

**Lists.** `GET /v1/processes` returns the processes the agent has records
of, oldest first, and can be narrowed by `state` and by `label=name=value`.
It answers in pages ([ADR 0039](0039-process-list-in-pages.md)).

### Publishing a request (Q67.2)

Prepare the optional script and `request.json` in a new sibling directory
named `<id>.creating`. Flush and close the files before renaming that
directory to `<id>`. Publication is the point of acceptance. Only the
published path can be passed to a runner. A crash after publication can
leave no evidence of launch, so the ordinary lost-runner rules apply.
A published directory missing its request is damaged. A directory that
has been withdrawn is absent.

Discard a failed preparation when possible. Clean abandoned creations
only at startup under exclusive state ownership. A periodic sweep could
race a writer. Never replace an existing process or reuse a staging
directory. An error publishing a request must not launch a runner.
This boundary concerns agent crashes. Flushing file contents alone
does not guarantee that a directory rename survives power loss.

Process record format 2 requires an explicit `request_id` string in
`request.json`. Only the empty string means anonymous. The record must
match the directory ID. Recover identity independently of execution
details. A readable ID still reserves that ID when the fingerprint is
unusable, but then no content comparison is possible. Compare only a
well-formed fingerprint after verifying that the record still names
the requested ID. Unknown formats and missing or ambiguous
identities remain unresolved. There is no migration of development state
([ADR 0021](0021-repository-layout-and-client.md)).

### Incomplete request recovery (Q67.1)

The
[restart experiment](../experiments/2026-12-request-recovery.md) shows
that an absent index entry can mean the command already ran. The agent
may admit new commands only after it has accounted for the identity of
every retained, published request. Each must be known to be anonymous or
have a trustworthy request ID. Two records claiming the same ID leave
that ID ambiguous.

- If any identity is unresolved, refuse **all new starts**, including
  requests with fresh IDs and requests without IDs. Refuse before
  creating a process record or launching a runner. Never choose between
  conflicting records by directory order.
- Keep serving status, diagnostics, file access and process management
  for readable processes. Report the degraded state and identify the
  affected directories in the log. Leave existing runners alone.
- A repeat that can be answered unambiguously without launching work
  still follows the rules above. Preserve a trustworthy ID even if the
  rest of the process cannot be read. An unreadable journal alone does
  not block unrelated starts.
- Preserve unresolved records for investigation. Resume admission only
  after repair and a complete, unambiguous rebuild. Restoring a file
  alone cannot repair the in-memory index. A refusal says nothing about
  whether an earlier attempt executed.

This covers detectable damage to retained state. Normal removal and
expiry release IDs. Entirely lost state and undetectable changes to a
valid record remain outside the guarantee.

### Reporting and repairing incomplete recovery (Q67.3)

Decide once at startup, before expiry or serving requests. Even a
transient failure to establish a retained identity leaves the index
incomplete for this run. Rebuilding while serving would have to coordinate
with starts, removals and live runners. Restart already provides an
exclusive rebuild and leaves runners alive.

Report `request_index_complete` on `GET /v1/agent`. This describes
identity recovery only. Log the affected process IDs and reasons locally.
After normal validation, refuse any start that would launch work and
any claim on a duplicate ID with 503 `request_index_incomplete`, even
when the fingerprints agree. There is no predictable retry interval.
Controllers must surface the refusal and reconcile earlier submissions.

Protect every affected directory, including every claimant of a duplicate
ID, even if a later read succeeds. Otherwise the first expiry pass could
erase the evidence before an operator can inspect it. Skip these records
during expiry and refuse process deletion with 409
`process_record_unresolved` before loading the process. Normal removal
and expiry continue for other processes. This protection applies to process
management. File access remains available for diagnosis and repair.

### Read-only recovery after a lost reply (Q81)

When the caller no longer wants to start work, it can look for a unique
`request_id` in process pages on the assigned target (ADR 0039). A match
identifies a retained record. Listing does not compare request bodies.
A miss leaves execution uncertain. The original request may still arrive,
or a record may be unreadable, removed or lost. Never infer permission
to submit again from a miss.

## Alternatives considered
- **Infer acceptance from a journal or output.** A full disk can leave
  neither even when the command ran. A separate acceptance marker would
  cost another inode and could itself be lost. The directory name already
  distinguishes published processes from withdrawals.
- **Skip an unresolved request and keep accepting work.** An apparently
  new ID can belong to the missing entry. Allowing anonymous starts
  would let a caller bypass the refusal by dropping the ID.
- **Abort startup on a damaged request.** This also takes away remote
  diagnostics and control of unrelated live processes during recovery.
- **Indexed lookup by request ID.** The agent already has the index.
  A lookup would avoid enumerating directories and loading unrelated
  records, but a miss would still be inconclusive. Keep the existing
  list for occasional investigation. Revisit direct lookup if a consumer
  requires bounded recovery, measurements show scans cost too much or
  another consumer needs the operation. The example reports uncertainty
  and the request ID without scanning the target.
- **Requiring a `request_id`.** It would make every client safe, but it makes
  the API awkward to explore with ordinary HTTP tools, which ADR 0012 counts
  as a strength.
- **Ignoring unknown fields**, as the configuration file does (ADR 0019). A
  field such as a deadline changes what the process does. An agent that
  dropped it would run the process without a deadline and say nothing. The
  configuration file is different: there a file for a newer agent must still
  start an older one, and security settings fail closed.
- **Looking the program up in the agent's `PATH`, whatever `env` says, and
  running what is found.** It is what starting a program does when nobody
  decides otherwise. A client that sets `PATH` to reach a tool it has just
  put on the machine expects the command to find that tool, as it would
  after `PATH=... tool` in a shell. It would get `start_failed` when the
  tool is only in its own `PATH`, and when the agent's `PATH` has a program
  of the same name, that one would run and nothing would say so.
- **Looking the program up in the `PATH` of the request.** It is what the
  shell does. The standard library looks only in the `PATH` of its own
  process, and the runner cannot change its own environment for one lookup,
  so the runner needs a lookup of its own for each operating system: the
  entries of `PATH`, the extensions of `PATHEXT`, the test for an executable
  file, each kept the same as the standard library's. That is about 300
  lines, and no requirement asks for them. PROC-1 is met by a full path, and
  a script gives the client the shell's lookup when it wants one. The
  refusal costs a few lines and leaves no request that runs another program
  than its sender meant.
- **Answering only once the command runs.** The answer would carry the
  process ID of the command and a failed start at once. It also makes the
  start request wait on a second process, and a client still needs the wait
  request for everything after that.
- **Treating a reused `request_id` as a repeat whatever the content.** The
  client would be handed a process that does something other than it just
  asked for.
- **Sequence numbers or UUIDs as IDs.** A sequence needs a counter that
  survives restarts and repeats after the state location is cleared. A UUID
  does not sort by time.

## Consequences
- Repeating the same start with a `request_id` prevents a duplicate only
  while the intended target retains the record (ADRs 0008 and 0030).
  After removal the same `request_id` can start a new process.
- A client can miss the `accepted` state if the runner records a start
  or an outcome before the agent reads the process.
- An older agent rejects unknown fields so a client can detect when
  the agent cannot honor a requested feature.
- A client that sets `PATH` to reach a program names that program with its
  directory, or sends a script. A request that does neither is refused with
  a message that says so, and starts nothing.
- A program named without a directory, in a request that sets neither
  variable, is found in the agent's `PATH`: what runs depends on the
  environment the agent was started with.
- A full volume can prevent a command's start and exit from being recorded.
  A client without a retained request ID cannot safely infer from a failed
  response that submitting the work again will run it only once.
