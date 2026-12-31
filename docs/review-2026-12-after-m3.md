# Review after M3

- **Date:** 2026-12-07
- **Reviewed:** commit `cd3931f` (M0 to M3 built, M4 to M7 design only)

This assessment describes `cd3931f`. Source locations, measurements and
test gaps refer to that revision. Read [§4](#4-confirmed-defects) for
the outcomes of F1–F12 and [§8](#8-deployment-and-contracts) for the
subsequent deployment evidence. The [design](design.md#6-open-questions)
tracks Q56–Q69 and the [plan](plan.md) tracks remaining work. Milestones
here use the original numbering. Under Q69, TLS and startup notification
split from M4 into M5 and M9. Self-update moved from M5 to M8, real
machines from M6 to M7 and release from M7 to M10.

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
  them; section 11 summarizes those assumptions.

## 2. Summary

The reviewers found no incorrect process outcome in the cases they tried.
Independent readers supported the lock and verdict protocol, record write
order, strict request checks, waiting requests and atomic upload. The
[later simplicity review](review-2026-12-simplicity.md#9-lost-runner-before-the-start-record)
identified a missing-start case outside those reproductions.

Three assumptions mattered most for planning.

- **Deployment.** Shell tests could establish survival after an agent kill.
  They could not establish what a service manager would do to a detached
  runner or a successor agent. Hosted Windows Server also left Windows 10
  logoff, service stop and fast startup untested.
- **Order of integration.** The first controller was optional at M7 and
  self-update (M5) preceded the launcher and target checks (M6) it depended
  on. The review proposed separating TLS from startup notification, then
  exercising the API with a Python controller and a launcher before update.
  Q69 records the change in sequence.
- **Scale.** Listing, capture, connections, concurrent followers and cursor
  work lacked bounds or representative targets. The review measured some
  costs and proposed limits. The [simplicity review](review-2026-12-simplicity.md)
  later challenged whether each limit addressed a requirement.

## 3. Bets register

Ranked by the cost of being wrong multiplied by the weakness of the evidence.
"Evidence" means something in the repository or measured in this review, not
an argument.

| # | Bet | Records | Evidence at review | Assessment |
|---|---|---|---|---|
| 1 | A runner detached by session (Unix) or console and job (Windows) survives whatever restarts the agent. | 0003, 0009, 0025 | Tests kill a stand-in agent from a test process. On hosted Windows every runner stays in a job. No test under a service manager, a service stop, or a logoff. `internal/detach/detach_unix.go:23` sets `Setsid` only. No document mentions control groups. | **High risk, not measured.** Under systemd's default `KillMode=control-group` a unit stop or restart kills the whole control group, which a new session does not leave. REL-3 names a service as the first startup mechanism. Same machinery as Q51. |
| 2 | The old agent can start the new one and exit, with whatever started the old one. | 0013, 0006 | None; not built. | **High risk, not measured.** A supervisor that tracks a main process either kills the new agent when the old one exits or starts a second agent beside it. There is no lock against two agents on one state location, and settling and age removal run before the port is bound (`internal/agent/agent.go:131-137`). The plan's only M5 spike is the Windows port handover. |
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


Each row pairs a reproduction at `cd3931f` with the later disposition.
S numbers refer to the [simplicity findings](review-2026-12-simplicity.md#4-findings).
The review reproduced the request in F12 directly. It did not test whether
a particular browser would deliver it to loopback.

| ID | Reproduction at review | Subsequent decision or fix |
|---|---|---|
| F1 | During or after a failed removal, `DELETE` could return `500` with the process already gone. Reusing its `request_id` returned `404 process_not_found` until restart. | Withdraw the process and its index entry together under the tracker lock (ADR 0027). |
| F2 | Eight parallel stops collided on `<path>.tmp-<pid>`. Two to five returned `500` in each of three rounds. | Serialize publication of the first stop request (ADR 0031). |
| F3 | A stop during leftover cleanup returned `202` with `stop`. After up to 24 hours of grace, `exited` omitted the stop. | Keep the acknowledged request visible. Natural exit still determines the outcome and the original grace period runs to completion (Q59). |
| F4 | A bare program with a request-supplied `PATH` used the runner's search path and ended `start_failed`. | Refuse ambiguous lookup with `invalid_request`, including `PATHEXT` on Windows ([ADR 0027](adr/0027-start-requests.md), S2). |
| F5 | After clock rollback, filename ordering kept two stale logs and only one of twelve current files under a three-file limit. | Order logs by numeric sequence across starts (ADR 0020). |
| F6 | One truncating write past the old offset between polls skipped the new prefix without `truncated`. | Compare the last delivered bytes in the read for new data. Checking only the first bytes, as proposed, would miss F7. |
| F7 | Resume after an in-place rewrite with the same first 256 bytes (e.g. a CSV header) silently skipped lines without identity reuse. | Check the delivered tail on resume too. F6 and F7 remain indistinguishable from append when that tail also matches ([ADR 0033](adr/0033-following-files.md)). |
| F8 | Two rotations between polls lost the entire intermediate file without an event. | Polling cannot see a file that appears and disappears between observations. Keep rotated files under matching names long enough to be seen (ADR 0033). |
| F9 | Upload replaced a symlink and left its target alone. Replacement also lost ownership, hard links and extended attributes. | Replace the named entry deliberately. Preserve permission bits, owner and group where supported and permitted. Hard links and extended attributes do not carry over ([ADR 0032](adr/0032-file-access.md), Q63, S13). |
| F10 | A cut upload returned `500 internal` with `unexpected EOF`. Unmapped errors exposed internal paths. | A short body is a `400 invalid_request`. Unclassified failures still log and return the error text by decision (ADR 0012, S12). |
| F11 | An idle connection still worked after 20 s. An upload stalled at 3 of 100 bytes still held its temporary file after 20 s. No cap covered connections, followers or waits. | Keep the idle timeout. The owner removed the transfer stall guard and connection cap because neither had a requirement ([ADR 0042](adr/0042-connections-have-an-idle-limit-only.md), S1). |
| F12 | In developer mode, `POST /v1/processes` with `text/plain`, a foreign `Origin` and a JSON body returned `201` and ran the command. | Reject browser-origin requests, check `Host` in developer mode and require JSON for JSON bodies ([ADR 0034](adr/0034-requests-from-a-browser.md), Q56). |

## 5. Findings by reading

These are hypotheses from source inspection at `cd3931f`. The reviewers
did not reproduce them. Check each claim separately before relying on it.
For example, [short staging names](adr/0032-file-access.md) now avoid
the upload filename limit. A directory listing may still see a temporary
file before publication.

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
  review raised whether sleep should count toward the deadline (Q60).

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
  temporary name. Listings and followers can see the partial file.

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

## 8. Deployment and contracts

**Deployment tests proposed at review.** Start a long command through the
API under a default Ubuntu 24.04 unit, restart the unit and inspect the
command. Repeat with a stand-in that starts its successor and exits. On
Windows 10, run the suite and exercise logoff, service stop and shutdown
with fast startup while a command runs.

**Later results.** The [systemd 255 experiment](experiments/2026-12-systemd-unit.md)
confirmed the first two risks in §3 on Ubuntu 24.04. With default settings,
restart, stop and killing the agent alone all ended the runners and commands.
Q58 settled ordinary restarts with [`KillMode=process`](adr/0040-unit-file-keeps-runners-alive.md).
A `Type=simple` handover could lose the successor or leave it unsupervised.
With `Restart=always` a second agent could start alongside it. Q66 remains
open for idle switches. Hosted Windows results cannot settle bet 3.

**Constraints identified at review**

- `serve` combined bind, serve and shutdown (`internal/agent/agent.go:129-179`).
  Fallback needed both a way to resume serving and knowledge of request IDs
  accepted by the successor. A new Unix session alone could not escape
  the unit's control group. The alternatives were moving runners out of
  the group or changing the unit's kill policy.
- **Mutual TLS.** The agent side extends cleanly. The acceptance harness
  hardcodes developer mode, `http://` and the default transport
  (`acceptance/harness_test.go:80,92`, `acceptance/transport_test.go:38`).
  The simulated reboot required developer mode, so reboot cases
  needed separate transport coverage in that harness.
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
  permissions, and running as another user is a non-goal. Q62 asks how
  to combine desktop access and privilege.
  `bash` is hardcoded (Q44). Default working directory and environment are
  whatever the agent was launched with, which differs between a unit, a
  session and an agent started by its predecessor.

**Contract proposals at review.** Page process listings, bound cursor
positions, accept cursors in request bodies, classify full disks, use fixed
internal error text and save record and cursor fixtures per release. Q64
and Q65 distinguish the pagination decision from the rejected body option.
Q57 settled renewal for new handshakes (bet 15).
The agent now reports a full disk as `500 disk_full` with the error text
(Q61). The
[deployment gate](state-compatibility.md) governs fixture compatibility
(Q67.5c). The portable guest suite and host disruption tests address Q68.

**Scope at review.** The reviewers found no requirement for HTTP/2,
`Range` alongside `offset`, label filters or `once=true`. They traced the
command-line client and Python SDK proposals to decision records.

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

**Behaviour observed at review.** The file API protected path roots but
allowed replacement of agent state, configuration and binaries (Q4).
Linux used `bash` from the runner's `PATH` without fallback (Q44) and
process groups alone (Q51). A Windows script could continue after its
current program stopped (Q50). F6–F8 exposed the limits of following
(Q55). These observations did not settle the corresponding questions.

**Thin records.** One alternative or none, or a consequence the code does
not bear out: ADR 0004, 0005, 0007, 0011, 0018, 0020 (silent on what is
logged), 0027 (never defines "same content"), 0030, 0031, 0033 (a cost
figure that was not measured). ADR 0014 has measurements for Windows and
none for Linux.

## 10. Tests and CI at the reviewed revision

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

## 11. Assumptions behind the assessment

The reviewers lacked deployment details (unit, service wrapper, scheduled
task or automatic logon, account and Windows 10 access) and the first
controller's owner, language and schedule. Sizing depended on daily command
volume and removal policy, peak capture and state volume capacity, and
request-line limits between controller and agent. The significance of
F6–F8 depended on rename versus copy-and-truncate rotation and fixed log
headers. These were inputs the review sought, not requirements.
