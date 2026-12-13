# Review after M3

- **Date:** 2026-12-07
- **Reviewed:** commit `cd3931f` (M0 to M3 built, M4 to M7 design only)
- **Milestone numbers:** those of the plan at that commit. `plan.md` now
  has another order (Q69). What this document calls M5 (self-update) is M8
  there, M6 (real machines) is M7, M7 (release) is M10, and its M4 is two
  milestones: mutual TLS is M5 and the startup notification is M9.
- **Status:** findings and proposals. Nothing here is a decision. A proposal
  that is taken up becomes an ADR, an open question in `design.md` or a change
  to `plan.md`.

## 1. Why and how

The project paused after M3 to check its architecture, assumptions and
implementation before building further. The design records and the code were
written by the same hands over a short period, and all 33 decision records
are accepted with none superseded. No decision has yet been tested by a real
controller or a real machine. The review was therefore built to produce
evidence that does not depend on the design's own reasoning.

Five passes:

1. **Bets register.** For each decision: what it bets on, what evidence
   supports it today, what would prove it wrong, and what a reversal costs.
2. **Requirements trace.** Every requirement ID in `design.md` against the
   acceptance cases that name it.
3. **Cold code read.** Four reviewers, one per subsystem, each given the code
   and the external contract and told not to read the decision records. A
   fifth compared the records with the code.
4. **Experiments.** A real agent driven through its API: 5,000 process
   records, 20 running processes, a 2 GiB file, a 20,000-file directory and a
   full state disk.
5. **Forward fit.** A sixth reviewer checked M4 to M7 against the code that
   exists.

Every finding in section 4 was reproduced twice: once by a reviewer, and
once independently, through the HTTP API of a running agent (F5 by running
the reviewer's test again). Findings in sections 5 and 9 were established by
reading and say so.

**Limits of this review.**

- Everything was run on macOS on ARM64. Windows and Linux code was read and
  cross-compiled, not run. Claims about systemd and Windows session
  behaviour come from documented operating system behaviour and are marked
  "not measured".
- The reviewers are instances of the same model that helped write the code.
  Fresh contexts and reproduction reduce shared blind spots; they do not
  remove them. The three bets at the top of section 3 deserve a reader who
  had no part in the design.
- Usage numbers (processes per day, log volume, how the agent is started on
  a farm) are not in the repository. Several judgements below depend on
  them; section 11 lists the questions.

## 2. Summary

**The core holds.** No reviewer found a case where the agent reports a wrong
outcome for a process. The lock-and-verdict protocol of ADR 0029, the order
in which records are written, strict request checking, the wait request and
the atomic upload were each judged sound by a reviewer who had not read the
reasoning for them. File transfer is fast and the idle agent costs nothing
measurable (section 7).

**Three things should change the plan before more is built on top.**

1. **How the agent is deployed has not been tested, and two decisions
   probably do not survive it.** A runner is detached from the agent's
   session and process group, but not from a service manager's control
   group. Under a systemd unit with default settings, restarting the agent
   kills every runner and tracked process, so REL-4 holds only for an agent
   killed from a shell. The self-update handover of ADR 0013 (the old agent
   starts the new one and exits) has the same conflict with anything that
   tracks a main process. Neither is measured; both are cheap to measure
   (section 8).
2. **Real machines and a real controller come too late.** Windows behaviour
   is measured on hosted Windows Server only, although ADR 0022 says the
   Windows spikes should run on Windows 10. The first real client arrives at
   M7 "if adopted". Self-update (M5) would be designed before the launcher
   and the real machines (M6) that determine how it must work.
3. **Nothing is bounded.** The process list, captured output, connections,
   concurrent followers and the follow cursor have no limits, and the
   requirements give no numbers to hold them to (PERF-1 has no targets).
   Each is harmless at small scale and each has a measured or confirmed
   failure at larger scale.

**Following loses data silently in more cases than the records say.** Three
were confirmed. One is listed as a known gap (Q55) but is easier to hit than
the record implies and has a cheap fix. Two are not recorded anywhere.

**Twelve defects were confirmed** (section 4). None corrupts an outcome. The
most consequential: in developer mode the agent accepts a start request
shaped like one a web page can send across origins; a failed removal makes a
`request_id` unusable until restart; concurrent stop requests are answered
`500`; and a stop request that was acknowledged can be ignored.

**The records and the code have drifted in places** (section 9). About 150
checkable claims were compared and about 110 held. The rest include
invariants of ADR 0029 that the code does not keep in every path, a
control group that ADR 0018 names and nothing implements, and three
documents headed "draft, nothing decided" that describe built behaviour.

## 3. Bets register

Ranked by the cost of being wrong multiplied by the weakness of the evidence.
"Evidence" means something in the repository or measured in this review, not
an argument.

| # | Bet | Records | Evidence today | Assessment |
|---|---|---|---|---|
| 1 | A runner detached by session (Unix) or console and job (Windows) survives whatever restarts the agent. | 0003, 0009, 0025 | Tests kill a stand-in agent from a test process. On hosted Windows every runner stays in a job. No test under a service manager, a service stop, or a logoff. `internal/detach/detach_unix.go:23` sets `Setsid` only. No document mentions control groups. | **High risk, not measured.** Under systemd's default `KillMode=control-group` a unit stop or restart kills the whole control group, which a new session does not leave. REL-3 names a service as the first startup mechanism. Same machinery as Q51. |
| 2 | The old agent can start the new one and exit, with whatever started the old one. | 0013, 0006 | None; not built. | **High risk.** A supervisor that tracks a main process either kills the new agent when the old one exits or starts a second agent beside it. There is no lock against two agents on one state location, and settling and age removal run before the port is bound (`internal/agent/agent.go:131-137`). The plan's only M5 spike is the Windows port handover. |
| 3 | What was measured on hosted Windows Server holds on Windows 10. | 0014, 0023, 0025, 0033; Q47, Q52, Q54 | Hosted CI only. | **Medium to high, cheap to settle.** Fast startup is on by default on Windows 10 desktop installations and leaves the boot identity unchanged (ADR 0023 says so). Removal semantics for open files, the close message to windows, and service stop and logoff are all unmeasured. One virtual machine answers all of it. |
| 4 | Following by polling with a cursor delivers every event exactly once. | 0033 | Unit and acceptance tests for the documented cases. Three silent-loss cases confirmed (F6, F7, F8). Cost measured: 2% of a core for 200 quiet files, 33% for a pattern over a 20,000-file directory. | **Medium to high for correctness.** Polling itself is defensible. The "exactly once" wording is not true as written. The fixes do not need file notifications. |
| 5 | Reading records from disk on every request is cheap enough, and the agent needs no index. | 0009, 0016, 0027, 0030 | Measured: a list costs about 62 µs and 430 bytes per record on a fast disk with a warm cache; 5,000 records take 0.3 s and 2.1 MB. Twenty concurrent lists raise the agent from 40 MB to 370 MB. The filter does not reduce the work. | **Medium.** The design is fine; the API is not. `GET /v1/processes` has no limit or continuation, the default retention is 30 days, and the Go client stops reading at 16 MiB (`client/client.go:52`), which is roughly 40,000 small records. This is hard to change once a controller depends on it. |
| 6 | The agent holds no process state in memory. | 0009, 0029 | It does hold one thing: `request_id` to process ID (`internal/tracker/tracker.go:66`), built at start and kept in step by hand. | **Medium.** Confirmed defect F1 is this map going stale. A second agent on the same state location (bet 2) would not share it. |
| 7 | The cursor can carry all state and travel in the query string. | 0033 | Tested for size with 256 files. A cursor with 5,000 positions cost a reviewer 37.6 s of CPU in one pass; the decoder bounds bytes, not work. | **Medium, cheap now.** A proxy with an 8 KiB request line limit breaks large cursors, and a cursor over Go's 1 MiB limit is answered in plain text, not the API's error shape. Accepting the cursor in a request body and capping positions closes both before any client holds a cursor. |
| 8 | Record formats are a contract between versions, kept by adding fields only. | 0009, 0010, 0013 | Unknown fields and events are ignored and tested. The format check is equality (`internal/process/dir.go:133,151`). Fixtures are all written by today's code. No record names the runner's version. | **Medium, cheap now.** A format bump would hide in-flight processes from both the new agent and the fallback. ADR 0013's "a version is removed only when no runner uses it" cannot be computed from what is recorded. |
| 9 | Best-effort capture without forcing writes to disk loses little. | 0004, 0005 | None. How much is lost at a power cut has never been measured. Directory entries are not forced to disk, so a process that was answered `201` can be absent after a power loss. | **Medium.** REL-1 is the reason the agent exists on a machine that hangs. First measured at M6 as planned. |
| 10 | Capture can be unbounded and resource limits are a non-goal. | 0005, 0010, 0030; non-goals | Measured on a full state disk (section 7). State lives on the operating system volume by default. | **Medium.** A process that floods stdout fills the system disk. Capture is then cut with no sign in the record, new starts fail with `500 internal`, and the outcome line was written only because it fitted an already allocated block. ADR 0030 rejected a size limit as needing "a policy that nobody has asked for"; a per-process cap is a smaller policy. |
| 11 | Single-host acceptance stands in for real machines until M6, and stage 2 reuses the suite by replacing one helper. | 0015, 0022 | The suite is strong on the API contract: every response is checked against the description. About 20 case files use the local file system directly, the suite runs `go build` at start, and a real reboot kills the test process. | **Medium.** The suite will not move to a virtual machine by swapping the helper. Decide the shape (suite on the machine with prebuilt binaries, plus an outer driver for power events) before more cases are written the current way. |
| 12 | Files and polling are a sufficient channel between agent and runner. | 0029 | Built and tested. Twenty runners used 0.2 s of CPU in 30 s. | **Sound, with two defects** (F2, F3). No reason to revisit the channel. |
| 13 | A lock is the only test of whether a runner is alive. | 0029 | Built and tested, including the crash windows. | **Sound.** Two caveats by reading: the same lock is held briefly by an agent that is settling, so a concurrent reader takes a dead runner for a live one until its next read; and a frozen runner counts as alive. |
| 14 | A versioned HTTP API with a waiting request fits the work. | 0012, 0016 | Built; the contract check is real. | **Sound.** HTTP/2 arrives with TLS, changes how a cut stream looks to a client, and no requirement asks for it. |
| 15 | Mutual TLS with two authorities and no host name check; every client has full access. | 0002, 0007, 0008 | Not built. | **Sound in outline, three gaps.** "Any HTTP tool" (ADR 0012) does not hold for chain-without-host-name checking. A follow never ends and connections have no idle timeout, so replacing the client authority does not end existing sessions: state whether renewal or revocation is meant. On Windows the state location gets no access control list, so a local standard user may be able to rewrite a script that an elevated agent then runs (by reading, section 5). |
| 16 | Go without cgo. | 0011, 0024 | Cross-builds for all targets. Binary 13.9 MB. A runner measured 12.4 MB resident on macOS, against "a few megabytes" in ADR 0011. | **Sound.** Twenty runners are about 250 MB resident on macOS; measure on the Linux and Windows baselines before quoting a number. |
| 17 | The boot identity sources are stable. | 0023 | Linux and macOS use kernel values. Windows is tested against a clock change on hosted CI. | **Sound on Linux and macOS.** Windows is part of bet 3. A wrong identity only changes the reported reason. |

## 4. Confirmed defects

Each was reproduced by a reviewer and again independently (section 1).

Fixed since the review: F1 to F7, F9, F10, and F12
([ADR 0034](adr/0034-requests-from-a-browser.md)). F4 is fixed by a
refusal: a request that sets `PATH` and names its program without a
directory is answered `invalid_request`, and the program is not looked up
in the request's `PATH` ([ADR 0027](adr/0027-start-requests.md)). For F9,
an upload replaces a symbolic link and keeps the target's permission bits,
owner and group as described in [ADR 0032](adr/0032-file-access.md). Of F11,
the idle connection is fixed. The upload that stops arriving and the missing cap on
connections were fixed and are open again by decision: no requirement is
broken by either
([ADR 0042](adr/0042-connections-have-an-idle-limit-only.md)). F8 is not
something the agent can notice: [ADR 0033](adr/0033-following-files.md) now
says so, and says which pattern keeps a client from losing the file. The
table is kept as it was written.

| ID | Defect | Where | Severity |
|---|---|---|---|
| F1 | A removal that fails part way (or is still in progress) leaves the `request_id` pointing at a process that no longer exists. Every later start with that `request_id` is answered `404 process_not_found` until the agent restarts. The failed `DELETE` answers `500`, and the process is already gone. | `internal/tracker/stop.go:59-68`, `internal/tracker/start.go:28,57`, `internal/process/store.go:137` | Medium to high |
| F2 | Concurrent stop requests for one process collide on one temporary file name (`<path>.tmp-<pid>`). With eight parallel requests, two to five were answered `500` in each of three rounds. "The first request stands" is not guaranteed. Every record write uses the same naming. | `internal/state/listen.go:66`, `internal/process/dir.go:75` | Medium |
| F3 | A stop request that arrives while the runner is stopping leftover processes is acknowledged (`202`, with `stop` in the answer) and then ignored. The process ends only when the grace period runs out, as `exited` with no `stop`. The grace period can be 24 hours. | `internal/runner/supervise.go:66-83` | Medium |
| F4 | `argv[0]` without a directory is looked up in the runner's `PATH`, not in the `PATH` that the request sets in `env`. The process ends as `start_failed`. | `internal/runner/command.go:55` | Medium to low |
| F5 | Old agent log files are pruned by name. After the clock steps back, the names of the current run sort first: its own earlier files are deleted and stale files with later names are kept indefinitely. With three files allowed and two stale ones, the run kept one file of twelve. | `internal/agentlog/fileset.go:130-139` | Medium (ADR 0023 says the clock of a system under test cannot be trusted) |
| F6 | A followed file that is truncated and rewritten past the delivered offset between two looks is delivered from the old offset, with no `truncated` event. One ordinary truncating write of a larger file is enough. Recorded as a known gap in Q55 and ADR 0033. A reviewer's fix: compare the cached checksum of the first bytes on every look, one small read per file. | `internal/follow/read.go:70`, `internal/follow/tail.go:36` | High for a consumer that treats the stream as complete |
| F7 | On resume with a cursor, a file that was rewritten in place and whose first 256 bytes are unchanged (a banner, a CSV header) continues from the old offset. Lines before it are skipped with no `lost` or `truncated` event. ADR 0033 mentions this only for a reused file identity; it needs no reuse. | `internal/follow/cursor.go:27`, `internal/follow/look.go:178` | High, same condition |
| F8 | Two rotations between two looks lose the whole middle file, with no event. Not recorded anywhere. | `internal/follow/look.go:85` | Medium to high |
| F9 | An upload to a path that is a symbolic link replaces the link with a regular file and leaves the target unchanged. Ownership, hard links and extended attributes of a replaced file are also lost. ADR 0032 does not say which is intended. | `internal/files/content.go:106,132` | Medium |
| F10 | Errors caused by the client are answered `500 internal` and logged as errors. An upload cut short gives `{"code":"internal","message":"unexpected EOF"}`. Unmapped errors reach the client verbatim, including absolute paths inside the state location. | `internal/server/respond.go`, `internal/server/files.go` | Medium |
| F11 | The HTTP server sets only a header read timeout. A connection idle for 20 s was still served, and an upload that sent 3 of 100 bytes was still held open after 20 s with its temporary file. Nothing caps connections, followers or waits. | `internal/agent/agent.go:150-158` | Medium to high once the agent listens on a network |
| F12 | The server checks neither `Content-Type`, `Origin` nor `Host`. A `POST /v1/processes` with `Content-Type: text/plain`, a foreign `Origin` and a JSON body was answered `201` and ran the command. That is the shape of a request a web page can send to another origin without a preflight, so in developer mode, the only mode that runs today, a page open in a browser on the same machine may be able to run commands. Whether a given browser delivers it depends on that browser's rules for requests to loopback; the agent does nothing to refuse it. ADR 0002 treats loopback as sufficient. | `internal/server/process_body.go`, `internal/server/server.go` | High on a developer machine; small to fix (require `application/json`, refuse a foreign `Origin` or `Host`) |

## 5. Findings by reading

Not reproduced. Each names what would confirm it.

**Process stack**

- A reader that meets an agent in the middle of settling takes the held lock
  for a live runner and reports `running` once (`internal/tracker/settle.go`).
  Self-corrects on the next read.
- If the final outcome line cannot be written (full disk, I/O error), the
  exit code is lost and the agent reports `runner_lost`, although the command
  finished (`internal/runner/runner.go`).
- A runner that is killed leaves its command running with nothing able to
  stop it, and a deadline is lost silently. This follows from keeping
  leftovers on request (ADR 0014) and is recorded as a consequence, but the
  client has no handle on the orphan.
- `tree.alive` on Unix counts zombies, `count` on Linux does not
  (`internal/runner/tree_unix.go:61`). Where nothing reaps, a stop waits the
  whole grace period plus ten seconds and reports `forced`.
- Process IDs are monotonic in memory only (`internal/process/id.go:28`).
  After a restart with the clock set back, "oldest first" is wrong.
- A process directory without `request.json` is never cleaned up, and a
  damaged one is logged on every list and never aged out.
- `env` and `argv` of every request stay in `request.json`, readable by the
  agent's group, until the process is removed. A credential passed through
  `env` is at rest for as long as retention lasts.
- `timeout_seconds` is measured on a timer that does not advance while a
  Linux machine is suspended (`internal/runner/supervise.go:43`). The
  deadline therefore excludes sleep. Hibernation is REL-4's own example, and
  nothing documents which is meant.

**Files and following**

- A rotated file is closed at the first end of file after its name is taken.
  Bytes written to it after that are lost (recorded in ADR 0033).
- A read error parks a file for the life of the stream; its identity is
  never forgotten, so a later file with the same identity is skipped.
- On Windows a `[` in a path cannot be escaped in a pattern, matching is
  case sensitive, and a directory that cannot be read is indistinguishable
  from "matches nothing".
- `once=true` does not end while a writer outpaces 1 MiB per look
  (`internal/follow/run.go:47`).
- A name swapped for a FIFO between the check and the open blocks the
  request with no way out.
- An upload fails for file names over about 240 bytes because of the
  temporary name, and the partial file is visible to listings and followers.

**Foundation**

- On NTFS the state location inherits its parent's access control list.
  `docs/configuration.md` says access is limited to the agent's account and
  group "where the file system has such permissions"; on Windows nothing is
  set. If the agent runs elevated and the parent grants users modify rights,
  a local user can rewrite `script.bat` before it runs.
- Startup cannot be interrupted while it settles processes, and a second
  signal is ignored.
- Log writes are synchronous under one lock. In developer mode a parent that
  stops draining stderr stalls every handler that logs.
- A partial write on a full disk leaves a broken JSON line in the agent log.
- Duplicate keys in the configuration file are accepted silently; a mistyped
  `processes.max_age_seconds` leaves the 30-day removal in force.

**HTTP surface**

- Shutdown cancels requests in flight at once, although the comment says
  they get the shutdown timeout. A checksum in progress answers `500` with
  "context canceled".
- `HEAD` reaches the `GET` handlers and runs the full work.
- A `request_id` is free again after removal, so a late retry of a start
  that succeeded, after a delete or the age limit, starts a second process.
- A repeated label name in a list filter keeps the last value silently.
- The Go client sets no deadline on any request; a wait longer than an hour
  is refused, not clamped.

## 6. Requirements trace

`design.md` section 3 has 51 requirement IDs. 30 are named by at least one
acceptance case. The 21 that are not:

| Group | IDs | Comment |
|---|---|---|
| Belongs to M4 to M6 | CONN-2, CONN-3, CONN-5, OPS-2, PLAT-3, PLAT-4, PROC-7, PROC-8, SEC-4, SEC-5, SEC-6, SEC-7 | Expected. |
| In scope of M0 to M3, no case | PERF-1 | No targets, so nothing to test against. Section 7 gives first numbers. |
| | PROC-4 | Processes longer than a day. Not testable directly, but nothing checks what changes over long runs (timers across suspend, log retention during a run, record growth). |
| | PRIV-1 | Standard user and system account. CI runs as one kind of account per operating system. |
| | OPS-1, REL-3 | "May be a service; must work without one." Only the without case is exercised. This is bet 1. |
| | OPS-4 | Running from another volume. |
| | PLAT-2 | macOS runs on pushes to `main` only. |
| Not testable as a case | CONN-1, IMPL-1 | |

REL-2 (reboot) has one case, and it simulates the reboot with a developer
setting. The acceptance suite skips four cases conditionally: one with
`-short`, and three on Windows (orderly stop of the agent, symbolic links in
a listing, permission bits). The orderly stop of an agent on Windows has
never run in any test.

## 7. Measurements

One machine: macOS on ARM64, fast local disk, warm cache, developer mode over
loopback. Treat the numbers as order of magnitude. A system under test with a
slow disk or a virus scanner will be slower.

| What | Result |
|---|---|
| Start request | 15 to 19 ms; about 52 a second with eight in parallel |
| `GET /v1/processes`, 1,000 finished records | 50 to 80 ms, 427 KB |
| `GET /v1/processes`, 5,000 finished records | 0.31 to 0.34 s, 2.1 MB; `state=running` filter 0.27 s |
| 20 concurrent lists at 5,000 records | 2.1 s; agent resident memory 40 MB to 371 MB |
| `GET` one process, repeat of a `request_id`, at 5,000 records | 0.6 ms each |
| Agent restart to serving at 5,000 records | 0.58 s |
| Runner, resident memory | 12.4 MB each (20 runners) |
| 20 runners polling, CPU | 0.21 s in 30 s in total |
| Agent idle with 20 running processes | no measurable CPU, 27 MB |
| Download 2 GiB | 4.5 GB/s |
| Checksum 2 GiB | 1.1 s |
| Upload 256 MiB | 720 MB/s |
| One follower, 200 quiet files | 2% of a core |
| One follower, pattern over a 20,000-file directory | 33% of a core, for as long as the client follows |
| Trivial finished process on disk | 6 files, about 8 KB |

**Full state disk** (32 MB volume as the state location):

- A process whose stdout filled the disk was reported `exited` with its real
  exit code. `stdout.log` stops at the point the disk filled and nothing in
  the record says so. A later line on stderr was lost.
- The `finished` line was written because it fitted the block already
  allocated to `runner.ndjson`, not by design.
- A new start is answered `500 internal` with the absolute path in the
  message. No partial directory is left, and a repeat with the same
  `request_id` behaves the same.
- Reading and listing keep working.

## 8. Fit of M4 to M7, and the order of the plan

From the forward-fit reviewer, with the code locations checked.

**Forces rework or a hard constraint**

- **Self-update handover against a supervisor** (bet 2). Besides the
  conflict itself: `serve` is one bind, serve and shut down function
  (`internal/agent/agent.go:129-179`), so "stop serving, wait, resume
  serving" does not exist yet; and an old agent that resumes after a
  fallback does not know the `request_id`s that the new agent accepted.
- **Runners under a service manager** (bet 1). Either the runner must leave
  the unit's control group (a transient scope, or delegation), or the
  deployment must set the unit not to kill the group, and the records must
  say so. Q51 should be decided together with this.

Measured since the review, on Ubuntu 24.04 with systemd 255:
[experiments/2026-12-systemd-unit.md](experiments/2026-12-systemd-unit.md).
Both bets fail as stated. Under a unit with default settings a restart, a
stop, and also a kill of the agent alone end every runner and tracked
process. Under `Type=simple` systemd ends the new agent when the old one
exits, and where it cannot, it starts a second agent beside it. The options
that the measurements leave open are under Q58 and Q66 in `design.md`.

**Moderate change**

- **Mutual TLS.** The agent side extends cleanly. The acceptance harness
  hardcodes developer mode, `http://` and the default transport
  (`acceptance/harness_test.go:80,92`, `acceptance/transport_test.go:38`).
  The simulated reboot needs developer mode, so restart and reboot cases
  can never run under TLS on one host: decide the test matrix explicitly.
  `listen.json` has no scheme.
- **Startup notification.** Needs a record of the previous agent start (for
  the start reason) and a persisted list of processes not yet reported as
  interrupted; today settling only logs them. Q43 is still open.
- **Record compatibility** (bet 8). Add the runner's version to the
  `started` event and keep a state directory written by each released
  binary as a test fixture, before any version is deployed.
- **Windows.** The agent has no service control code, so OPS-1 on Windows
  means the launcher or a wrapper. Undecided for the launcher: no user
  logged on, several sessions, logoff. Low confidence and worth a test: a
  logoff may deliver a console event to an agent in session 0, which the
  agent treats as a stop request.
- **Linux.** PROC-8 puts the agent in the desktop session, so it runs as
  the desktop user. PRIV-1 says the typical deployment has full
  permissions, and running as another user is a non-goal. These conflict.
  `bash` is hardcoded (Q44). Default working directory and environment are
  whatever the agent was launched with, which differs between a unit, a
  session and an agent started by its predecessor.
- **Stage 2 acceptance** (bet 11).

**Order of the plan**

- Real machines are at M6, after self-update. M1 to M3 rest on assumptions
  that only a real machine tests, and M5 depends on how the launcher
  restarts the agent, which is M6.
- ADR 0012 says the first client is written in Python. A Python client is
  "if adopted" at M7. No real controller touches `/v1` until after
  everything else is built.
- M4 joins mutual TLS with the startup notification. Without mutual TLS the
  agent cannot be put on a network at all; the notification can follow.

**Scope.** Nothing large is built without a requirement. Small items with
no requirement behind them: HTTP/2, the `Range` header beside `offset`,
label filters, `once=true`. The command-line client and the Python SDK come
from decision records, not requirements.

## 9. Records against the code

A reviewer extracted about 150 checkable claims from the decision records
and design documents and compared each with the code. About 110 held. The
main claims below were checked again against the code. All by reading
unless a defect number is given.

**What "accepted" does not yet mean.** ADR 0006, 0008 and 0013 are entirely
unbuilt. Partly unbuilt: 0001 (notification), 0002 (only the refusal to
start exists), 0007 (no authentication to bound access yet), 0010 (binaries
and credentials locations), 0012 (HTTP/2, update endpoints), 0015 and 0022
(stage 2), 0017 (`interpreter`), 0018 (control group), 0019 (TLS settings),
0021 (launcher, command-line client), 0023 (notification).

**The record says one thing and the code does another**

| Record | It says | The code |
|---|---|---|
| ADR 0018 | On Linux a control group holds every descendant, with the process group as the fallback. | There is no control group code. A child that starts a session of its own is neither stopped nor counted, so PROC-11 does not hold for it. ADR 0014 and Q51 say so; ADR 0018 does not. |
| ADR 0004 | Evidence, records included, is not forced to disk write by write. | Every record is forced to disk (`internal/process/journal.go:37`, `internal/state/listen.go:58`). No directory is. The decision to force records is written only in `architecture.md` and in comments. |
| ADR 0029 | An answer that says "not finished" means the runner was alive when it was made. | A repeated start answers from the records without looking at the lock (`internal/tracker/start.go:58`). |
| ADR 0029 | The agent writes an outcome only while it holds the lock. | Two of three paths do not take it (`internal/tracker/start.go:75,131`). Harmless today, since no runner can exist then. |
| ADR 0029 | A process never has both an outcome from the agent and a command that starts afterwards. | A runner that cannot get the lock for five seconds runs the command anyway (`internal/runner/runner.go:29,78-91`). The record allows that only on a file system without locks. |
| ADR 0030 | A removal that fails "changes nothing". | F1. |
| ADR 0031 | `202` means the stop is asked for. | F3. |
| ADR 0032 | The removal of the root of a file system is refused. | Only `/` and a drive root are (`internal/files/errors.go:113`). A mount point, such as a persistent volume, is emptied by a recursive removal. |
| ADR 0005 | One tailing mechanism serves captured output and other files. | Three code paths with like parameters: `internal/tracker/output.go`, `internal/follow/tail.go` and the follower. |
| ADR 0019 | Exit code 2 when the command line is wrong. | `serve` without `--config` and `--dev` exits 1, and tests pin that. |
| ADR 0033 | A look costs one `stat` call per file. | A pattern expansion per pattern, then two calls per matching file, including files beyond the limit of 256 (measured in section 7). |
| ADR 0014 | After a kill the runner waits up to ten seconds. | It can wait twice. |
| ADR 0010 | An agent never picks up a process from another boot, and must not rely on locking on the persistent volume. | ADR 0029 keeps a process whose runner holds the lock whatever the boot identity, and requires locks in the state location. ADR 0010 is not amended. |

**Decisions that exist only in code**

- No check of `Content-Type`, `Origin` or `Host` (F12).
- A runner ignores termination signals and the Windows logoff and shutdown
  events (`cmd/remote-agent/main.go:25`, `internal/cli/cli.go:74-76`). This
  decides how an operating system shutdown or a service stop meets runners,
  which is what Q47 asks.
- "The same content" for a `request_id` is a checksum over the normalized
  request. `"env": {}` differs from leaving `env` out and is answered `409`.
- A record with an unsupported format makes its process invisible in lists
  and `500` on get and delete; it is never settled or aged out. The likely
  cause is a fallback after an update that raised the format.
- Nothing stops two agents from sharing a state location.
- File operations are not logged. A recursive removal by a client leaves no
  trace in the agent log. ADR 0020 does not say what is logged.
- A resumed download has no validator, so a file replaced between two reads
  is joined silently.
- The runner's own outcome wins over a verdict when both exist, and there is
  a third kind of `interrupted` with no `interrupt_reason`.
- Limits and timeouts: header read 10 s, shutdown 5 s, rename retry 2 s on
  Windows, 1,024 job members, cursor prefix 256 bytes.

**Documents that disagree**

- `docs/api.md` calls `script_file` a name; `api/openapi.yaml` and the code
  give the absolute path. The error table in `api.md` lacks
  `process_not_finished`, and its agent example lacks `boot_id` and
  `boot_mode`.
- `architecture.md`, `api.md` and `plan.md` are headed "Draft for review",
  and `design.md` and `CLAUDE.md` call the first two undecided. Both describe
  built behaviour, and `architecture.md` lists the self-check role and
  `updates.ndjson` without marking them unbuilt. A reader cannot tell which
  parts are settled.
- ADR 0029 says in its decision that the runner keeps polling and in its
  consequences "until M3". `internal/runner/supervise.go:14` still says file
  notifications will replace the polling.
- ADR 0032 says the agent opens every file it reads with all sharing rights.
  Captured output is opened the plain way (`internal/tracker/output.go:77`).
  Only `CLAUDE.md` records the exception.
- ADR 0017 says a client may name an interpreter. ADR 0026 and Q49 say it is
  not built.

**Open questions the code has already answered:** Q4 (nothing is refused
but a path root, so the agent's own state, configuration and binary can be
replaced through the file API), Q44 (`bash` from the runner's `PATH`, no
fallback), Q50 (the script goes on), Q51 (process group only), Q55 (the gaps
are accepted).

**Thin records.** One alternative or none, or a consequence the code does
not bear out: ADR 0004, 0005, 0007, 0011, 0018, 0020 (silent on what is
logged), 0027 (never defines "same content"), 0030, 0031, 0033 (a cost
figure that was not measured). ADR 0014 has measurements for Windows and
none for Linux.

## 10. Tests and CI

- **Strong:** the acceptance suite checks every response against the API
  description and refuses unlisted fields; import and dependency rules are
  enforced by tests that guard against passing vacuously; the tracker tests
  cover the crash windows of settling with a table.
- **Agent-side concurrency is untested.** No test calls the tracker from
  several goroutines. F1 and F2 are both of this kind.
- **Server tests never use a socket.** All use a response recorder. Cut
  streams as a client sees them, shutdown with requests in flight, stalled
  clients and server timeouts are untested, and the server is constructed
  inline so its settings cannot be tested.
- **The race detector does not see the agent as it runs.** The race job
  instruments test binaries. The agent and runner that the acceptance suite
  starts are built without it.
- **Skips that may hide a gap:** the only test of the close-message stop
  path skips when the machine does not let a test open a window, which may
  be every hosted run; whether it ever runs should be checked in a CI log.
- **CI does not check `gofmt`**, although the conventions require it.
- **No failure injection in the store:** no test for a write that fails, a
  full disk, or a create interrupted at each step.
- **No test at scale.** Nothing puts a number on listing or following.

## 11. Questions for the owner

Judgements above depend on these, and the repository cannot answer them.

1. How is the agent started on a real system under test: a systemd unit, a
   Windows service wrapper, a scheduled task, automatic logon with the
   launcher? As which account?
2. How many processes does one machine run per day, and does the controller
   remove them? This decides whether listing needs a limit now or later.
3. How do the programs under test rotate logs: by renaming, or by copying
   and truncating? Do their logs start with a fixed header?
4. What is the worst case for captured output, and how large is the volume
   that holds state?
5. Is there anything between the controller and the agent that limits the
   length of a request line?
6. Is a Windows 10 machine or virtual machine available now?
7. Who writes the first real controller, in which language, and when?

## 12. Proposed next steps

In order. Each is a proposal.

1. **Fix F12 first, then F1 to F5, F9, F10 and F11, each with a test that
   fails without the fix.** They are small and independent of every open
   decision. F1 and F2 also call for a concurrency test of the tracker in
   general.
2. **Decide what following promises, then fix F6 to F8 or document them.**
   The answer to question 3 decides how much matters. The fix for F6 is
   small enough to do in any case. Correct the "exactly once" wording in
   ADR 0033 to match.
3. **Run two experiments on real machines before M4.**
   - Ubuntu 24.04, agent as a systemd unit with default settings: start a
     long process through the API, restart the unit, read the process.
     Repeat with a stand-in that starts a child and exits, to see what a
     handover does.
   - Windows 10: run the existing suite, then a logoff, a service stop and a
     shutdown with fast startup while a process runs.
   The results settle bets 1 to 3 and Q47, Q51, Q52 and Q54, and may
   supersede parts of ADR 0013 and ADR 0025.
4. **Harden the contracts that are cheap to change today:** a limit and a
   continuation on `GET /v1/processes`; the cursor accepted in a request
   body, with a cap on positions; an error code for a full disk and fixed
   text for internal errors; the runner's version in the `started` event; a
   stored fixture of records and of a cursor per released version.
5. **Reorder the plan:** mutual TLS alone; then a small real controller in
   the language of the first client; then a thin real-machine slice with a
   launcher skeleton; then self-update; then the startup notification.
6. **Give PERF-1 and the unbounded things numbers:** a target for listing
   and for the cost of a follower, a cap on captured output per process or
   a stated reason for none, and limits on connections and followers.
7. **Bring the records back in step with the code** (section 9): amend or
   supersede ADR 0004, 0010, 0018 and 0029 where the code is right, fix the
   code where the record is right, and replace the "draft" banners with a
   statement of which parts are built.
8. **Ask one reader who had no part in the design** to review bets 1, 2 and
   4 and the records behind them.
