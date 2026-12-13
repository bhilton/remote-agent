# Simplicity review

- **Date:** 2026-12-12
- **Reviewed:** commit `bed9491` (M0 to M3 built, the list in pages from M4,
  everything else design only)
- **Status:** findings and proposals. Nothing here is a decision. A proposal
  that is taken up becomes an ADR, a change to a requirement in `design.md`,
  or a change to `plan.md`.
- **Decided since:** see "Decisions taken" below. The sections after it
  describe the design as it was when reviewed.

## Decisions taken

All on 2026-12-12, by the owner. "Not built" means the decision is accepted
as design and the code, the API description and the record it changes are
as they were; they change together in the slice that builds it.

| Recommendation | Decision | Where it is recorded | State |
|---|---|---|---|
| 1 | REL-4 is a "must". | `design.md`, ADR 0003 | Done |
| 2 (S1) | Remove the stall guard and the limit on open connections. | [ADR 0042](adr/0042-connections-have-an-idle-limit-only.md), which supersedes ADR 0035 | Built |
| 3 (S17) | The shipped unit file carries `KillMode=process`; no scope per runner. | [ADR 0040](adr/0040-unit-file-keeps-runners-alive.md), which supersedes ADR 0036 | Done; M7 builds the unit file and its case |
| 4 (S18) | Decided otherwise than recommended: renewal only. A replaced file applies to new connections, and a client is cut off by replacing the client CA and restarting the agent. A second opinion found that closing connections does not remove a hostile client that had full access. | [ADR 0041](adr/0041-replaced-certificates-apply-to-new-connections.md), which supersedes ADR 0038 | Done; M5 builds it |
| 5 (S21) | Formats may change freely until the first deployed version. The fixtures moved from M4 to a step of M7. | ADR 0021 (amended), `plan.md` | Done |
| 6 (S2) | A start request that names a program without a directory and sets a variable the lookup reads (`PATH`, and `PATHEXT` on Windows, names compared as the operating system compares them) is refused as `invalid_request`, with a message that says to give a full path or use a script. The runner's own lookup goes. | ADR 0027 (amended), `api/openapi.yaml` | Built |
| 7, in part (S5, S12) | The two log size settings become constants and the start time leaves log file names; the agent's own error text is shown to the client. | ADR 0020 and ADR 0012 (amended), `api/openapi.yaml` | Built |
| 7, in part (S10, S11) | The `sha256` parameter on upload goes; the name pattern on listings goes. A request that still sends either is refused as any parameter the endpoint does not list is, with `invalid_request`. | ADR 0032 (amended), `api/openapi.yaml` | Built |
| 7, in part (S3, S9) | Kept: the `Range` header and `boot_mode` stay as they are. | Here | Done |
| 7, in part (S14, S15) | A followed file whose read fails is reported once and tried again on the next pass, in place of being parked; a file that is already ending is given up. The cursor keeps only the checksum of the last delivered bytes; the checksum of the first bytes and the branch for a cursor without the other one go. | ADR 0033 (amended), `api/openapi.yaml` | Built |
| 7, in part (S6) | Kept: the count of leftover processes stays. A yes or no would need the same check of each member on Windows to be right, the cheap test on Linux also counts a process that has exited and was not collected, and the number is evidence that a command left processes behind. The [hosted Linux scan measurements](experiments/2026-12-perf.md) are provisional. | Here | Done |
| 7, in part (S13) | Decided by the owner, against the recommendation to keep writing through: an upload to a symbolic link replaces the link, because that is what a user expects of an upload to a path. The new file keeps the permission bits and owner of the file the link led to; a link that leads to nothing is replaced by a new file; a link that leads to a directory is refused. | ADR 0032 (amended), Q63 in `design.md`, `api/openapi.yaml` | Built |
| 8 (S20) | Decided otherwise than recommended, toward less: the cursor stays a query parameter and no request body is added. Nothing sits between a controller and the agent, and a cursor for 256 files is a few kilobytes against a limit of 1 MiB. The item left M4. A cursor that names more files than one request may follow is refused. | Q65 in `design.md` (resolved), ADR 0033 | Built |
| 3, the rest (S23) | The handover, rights and scope experiments and the D-Bus module are removed from the repository. The restart experiment and its workflow stay until the acceptance case of ADR 0040 runs the agent under the shipped unit file, and go then. The experiment document keeps every table and names the commit that holds the program. | ADR 0040 (amended), `plan.md` | Built. M7 retires the restart experiment and workflow when the case runs. |
| 10 | Adopted as a working rule: a mechanism is built for a requirement, a promised contract, or a measured failure of one; a behaviour that a review reproduced with nothing broken is a question for the owner. A slice names the requirement IDs it serves. | "How we work" in the project instructions; the slice skill | Done |
| 9 | Two rules for what is written from now on: a record only for a decision that had a real alternative, amended in place when the decision changes; a standing rule in the project instructions only for a trap, in a sentence, with a pointer to the record. Existing records stay as they are. Not taken: moving the resolved questions out of `design.md` (question numbers are cited 123 times and that list is their index), and a checklist for M7 (the plan already has it). | "How we work" in the project instructions | Done |
| 2, the rest | Kept: the agent speaks HTTP/1.1 only after the stall guard and the connection limit are gone. The reason becomes that developer mode and TLS speak one protocol, so what the suite tests is what runs. ADR 0037 is amended in place with that reason in the slice that removes the two mechanisms. | [ADR 0037](adr/0037-http-1-1-only.md) (amended) | Done |
| Section 9 | A defect by reading, to be reproduced by a test first: a process whose runner is gone is given the outcome `interrupted` with `runner_lost` in every state, also when no start was recorded. `start_failed` is then written only by a runner that tried to start the command and could not. The detail for a process without a recorded start says that the command was most likely not started. | ADR 0029 (amended), `api/openapi.yaml` | Built. The agent itself still writes `start_failed` in one case, when it could not start the runner at all (ADR 0027): no runner existed, so it is certain that the command did not run. |
| 11 | One path for every command. Decided beyond the recommendation: the start request takes an option to wait for the end and an option to return the captured output, so that a short command takes one request (PROC-12, new). The record is removed with a second request. A helper in the client alone was not chosen, because the first controller is written in its own language. A trivial command is measured on Windows and Linux with the PERF-1 targets; a start on Windows 10 that costs a large part of a second reopens the one path. | PROC-12 and Q75 in `design.md`, M4 in `plan.md` | Options built (ADR 0043). [Hosted baseline](experiments/2026-12-perf.md) recorded. Representative runs still open |

## 1. Why and how

The review after M3 ([review-2026-12-after-m3.md](review-2026-12-after-m3.md))
looked for defects and for bets without evidence. This one asks the opposite
question: is any part of the design heavier than the problem, and would a
simpler design be as robust?

The design and every decision record were written by the same hands, and
each record argues its own case well. A review that starts from the records
mostly confirms them. The method was built around that.

**The yardstick was fixed before anything was read.** A mechanism is anything
a maintainer must understand to change the code safely: a protocol, a file
format, a lock, a loop, a limit, a special case, a setting, an API parameter.
A mechanism is justified only by:

- a requirement in section 3 of `design.md` as written, where the mechanism
  is about the simplest one that meets it on Windows and Linux; or
- a failure that was measured or reproduced, or documented operating system
  behaviour that makes the simpler form wrong.

"Might be needed later", generality with one user, a setting nobody asked
for, a defence against a client that the requirements trust, and a
well-argued paragraph are not justifications. Every finding had to say what
would be deleted and what would then fail.

**Five readers, none of whom saw another's work.**

1. *Baseline.* One reader saw only the goals, non-goals and requirements and
   designed the simplest agent that meets them. A second reader then
   compared that baseline with what was built.
2. *Process code, file and follow code, server code.* Three readers read the
   code without the decision records, the architecture documents, the
   earlier review or the project instructions.
3. *Records.* One reader took all 39 decision records and asked of each what
   the cheapest alternative is and what it would lose.

**Each reader's findings went to a separate agent whose task was to refute
them**, with access to everything, including the earlier review and the
experiments. An argument in a record did not count as evidence. Outcomes:
*stands*, *narrowed* (a part survives), *refuted*, *undecided* (needs a
measurement or the owner).

Readers also had to list the heaviest mechanisms they examined and found
justified, because a reviewer asked to find excess finds it.

**Numbers.** 54 findings from five readers. After refutation: 28 stand, 20
were narrowed, 5 were refuted, 1 is undecided. Many are the same mechanism
found by several readers; section 4 merges them into 26 items.

**Limits of this review.**

- All agents are instances of the model that helped write the code. Fresh
  contexts and a refutation pass reduce shared blind spots and do not remove
  them.
- The code readers did not read the records, but code comments cite them and
  give their reasons.
- Each reader was held to 12 findings, ranked by complexity removed. They
  report 30 smaller ones left out.
- One refuter judged each reader's findings, not a panel. Where two refuters
  reached different outcomes for the same mechanism, section 4 says so.
- Line counts were checked by the refuters and, for the largest items, again
  by hand. Nothing was deleted to prove that the simpler form works.
- The measurement in section 6 was made on macOS on ARM64.

## 2. Summary

**The core holds, and it is close to minimal.** The reader who saw only the
requirements arrived at the same shape: one runner per command that is its
parent and outlives the agent, a file lock as the test of whether a runner
lives, records on disk as the only truth, a stop request as a file the
runner polls, output written straight to files, and following by polling
with a file known by its identity. In four places the built design is
lighter than that baseline (section 8). No reader proposed a different
architecture.

**The excess is at the edges, and it has four sources.**

1. **Defences against a client that the requirements trust.** The stall
   guard, the limit on open connections and the HTTP/1.1-only rule that
   protects both are the largest item: 461 lines of code, about 1,200 lines
   of tests, three settings and four standing rules, with no requirement
   behind them. Three of the five readers found this independently, in four
   findings, and every refutation failed.
2. **Mechanisms that came from the project's own earlier review.** The
   connection limits (F11), the runner's own program lookup (F4) and the
   stop bookkeeping (F3) each answer a finding that a reviewer reproduced.
   A reproduced behaviour was taken as a reason to build, although in each
   case no requirement was broken. The earlier review also proposed the
   fixtures per released version and the limits on connections. A review
   that looks for what could go wrong produces mechanisms unless each one is
   held against a requirement.
3. **Decisions for milestones that are not built, made in more detail than
   the evidence supports.** The systemd scope over D-Bus (ADR 0036) and the
   selective closing of connections after a replaced client CA (ADR 0038)
   both have a simpler form that meets the requirement as written, and for
   the first the experiment already measured that the simpler form works.
4. **Contracts frozen before anyone consumes them.** Records that change
   only by adding fields, a request encoding that never changes, a cursor
   that only grows, and fixtures per released version, with no release, no
   tag and no deployed agent.

**What taking every surviving finding would remove:** roughly 1,600 of
11,000 lines of shipped code, about 2,500 lines of tests, 5 of 12 settings,
about 2,000 lines of experiment code, one planned dependency, and about
eight of the standing "do not" rules in the project instructions. That is
an upper bound. Section 10 recommends taking a part of it.

**One requirement carries the largest block of the design.** REL-4, that a
tracked process keeps running when only the agent restarts, is a "should".
The runner role, detaching, the lock, control files, the verdict, settling
on read, ADR 0036 and the version retention planned for self-update all
follow from it. Every reader named it. Given REL-4, the readers found the
built form near minimal; the question is whether the owner wants REL-4, and
that is section 5.

**The record-keeping is heavy for the size of the project** (section 7):
39 records and about 3,100 lines against about 11,000 lines of shipped code,
one rule typically written in four places, and 74 question numbers.

## 3. What was examined and found justified

Each of these is heavy, and every reader who looked at it concluded that it
has to be. They are listed so that they are not raised again without new
evidence.

| Mechanism | Why it stays |
|---|---|
| One detached runner per command | PROC-2 and PROC-6 with REL-4. Only a parent can collect an exit status on Linux, and on Windows the exit code needs a handle that was open at the exit. Rests on REL-4 (section 5). |
| Runner lock as the only test of a living runner; the verdict; settling on read | REL-2. The operating system frees the lock at any death and at a reboot; a process ID can be reused. |
| Windows process tree: job object, suspended start, break event and close message, members asked one by one | PROC-5, PROC-7, PROC-11. Windows has no signals and no usable parent links. The member check rests on a measured lag in the job's numbers. |
| Durable records: temporary file, flush, rename; a flush per journal line | PROC-2, REL-1. An outcome has to survive a crash right after it. |
| Following by polling, a file known by its identity, the last 256 delivered bytes compared in the read | LOG-4. F6 and F7 of the earlier review reproduced silent loss with size and first bytes alone. |
| The follow cursor and resume | LOG-3, which is a "should". Near the lightest resume that survives an agent restart. |
| Opening client-named files with every sharing right on Windows | LOG-4. A file opened the plain way cannot be rotated by its owner; a test reproduces it. |
| Upload by temporary file, flush and rename, with the owner of the replaced file kept | FILE-1 on a machine that hangs. Writing in place truncates first, and PRIV-1 makes root the usual account, so a replaced file would change owner. |
| Boot identity | REL-2. It decides an outcome, not only a reason: a process still `accepted` when the machine went down is reported interrupted, and without the identity it would read `start_failed` for a command that may have run. |
| Agent log as a set of files ordered by a sequence number | OPS-3 with OPS-1. Rename rotation fails on Windows while a file is read, and ordering by time deleted the wrong files after the clock was set back (F5). |
| Refusing requests with an `Origin` header; the `Host` check in developer mode | SEC-9 as written. `Host` is the only check that sees DNS rebinding. |
| The list of processes in pages, with the bound of 1,000 records per request | Measured: 62 µs a record, and a filter does not reduce the work. Reading until a page is full makes every filtered request read the whole store. |
| Nine error kinds for file requests | Each class must be recognised to stay out of the `500` path (F10); once recognised, its own code is one constant. |
| Script file rules on Windows | PROC-10 as written and documented behaviour of the command interpreter. |

## 4. Findings

"Found by" names the readers: B is the baseline comparison, P the process
code, F the file and follow code, S the server code, R the records. Lines
are non-test lines unless said otherwise.

### 4.1 Built, with no requirement behind it

| # | Mechanism | Found by | After refutation | What would go | What is lost |
|---|---|---|---|---|---|
| S1 | Stall guard on every body read and response write; limit on open connections; `connections.*` settings; status `408`; HTTP/1.1 only as the rule both rest on (ADR 0035, ADR 0037) | B, S (twice), R | Stands, four times | `stall.go` (257), `connlimit.go` (158), two settings, one error code, about 1,200 test lines, four standing rules. `ReadHeaderTimeout`, the idle timeout and Go's default TCP keep-alive stay. | A client that is alive but hung holds one connection and one open file. A write to a client that vanished lasts until TCP gives up, about 15 minutes on Linux. The idle timeout stays a setting if the acceptance suite is to keep showing the idle close. |
| S2 | The runner's own lookup of a program in the `PATH` and `PATHEXT` of the request (ADR 0027, from F4) | B, P, R | Stands once, narrowed twice | Up to 296 lines in three files, 453 test lines, one acceptance case, one standing rule. | Plain removal has a trap: a name present in both paths would silently run the agent's copy. Two safe lighter forms: refuse a bare program name together with `PATH` in `env` (a few lines), or try each entry with `exec.LookPath` (about 70 lines; a `PATHEXT` set by the request is lost). |
| S3 | The `Range` header beside the `offset` parameter (ADR 0032) | B, F, S, R | Stands, four times | About 70 lines, status `206` and `416`, the rule that `Range` excludes `offset` and `follow`. | Resuming with a download tool's own resume option. Any tool can send `offset`. The Go client never sends `Range`. |
| S4 | Hand-written decoder for the configuration file (ADR 0019) | B, S | Stands, twice | About 100 of the 210 lines of `file.go`; each setting is declared in four places today. `encoding/json/v2` in the Go release that `go.mod` names matches names by exact case, collects unknown members and names the setting in a type error. | A `null` value would pass as unset. Confirm the behaviour of the library before relying on it; the refuter tried it, this review did not repeat that. |
| S5 | `log.max_file_mb`, `log.max_files`; the start time in log file names | B, S | Stands for these parts | Two settings become constants (about 30 lines). File names become `agent-<sequence>.log`; the ordering of files that share a number and its two tests go (about 20 lines). | Nothing a requirement names. OPS-3 asks for structured logs. |
| S6 | Exact count of leftover processes, `leftover_children_stopped` (ADR 0018) | P | Stands | About 155 lines, three files per operating system, the rule never to use the job's own numbers. Today every command exit on Linux reads the status of every process on the machine. | The figure is the only record that a command left processes behind. PROC-11 asks that they are stopped, not counted; a yes or no would keep the evidence. |
| S7 | Stop bookkeeping: the request time in `stop.json`, the first request kept under a lock, a stop merged into a finished process (ADR 0031, from F3) | P | Stands | About 70 lines, 215 test lines, three invariants. | Any trace of an acknowledged stop that no runner took up, and a stop is not visible for up to 250 ms. It reverses a decision made this month (Q59). |
| S8 | Labels on a process and the label filter on the list | P | Stands | About 45 lines, two pieces of API. | Today the only way a controller can mark a process, for example as a preparation step. No requirement names labels. |
| S9 | `boot_mode`: detection of safe mode, a setting, an API field (ADR 0023) | S | Stands | About 60 lines, one setting, one field. `recovery` is never detected and only repeats the configuration. | PLAT-3 and PLAT-4 ask the agent to run there, not to report it. The startup notification (M9) is the natural point to build it. |
| S10 | `sha256` parameter on upload, checked by the agent | F | Stands | About 32 lines, one parameter, status `422`. | A corrupt upload lands before it is noticed; the answer still carries the checksum of what was written. |
| S11 | Name pattern on directory listings | F | Stands | About 30 lines, one parameter, two refusals. | The client filters the names itself. |
| S12 | The agent's own error text hidden from clients | S | Stands | About 20 lines and the rule about choosing `fail` or `failFile`. | Nothing: every client may read every file, the agent's log included (CONN-4, FILE-1). Today a start that fails on a full disk tells the client nothing. |
| S13 | An upload to a symbolic link writes the file the link leads to | F | Narrowed to this part | 22 lines and about 250 test lines. Keeping the owner stays (section 3). | An upload to a link would replace the link, as `mv` does. |
| S14 | Parked files in the follower | F | Stands | About 25 lines and a third state of a file. No test covers it, and the earlier review lists it as a weakness. | Nothing: retrying from the same offset also recovers within the request. |
| S15 | The cursor checks a file by its first 256 bytes as well as by the last 256 delivered | F | Narrowed to this part | About 50 lines and the branch for a cursor without the second checksum. The version field stays. | Nothing found: no test shows the first check catching what the second misses. |
| S16 | Smaller items, each narrowed to a part | P, F, S | Narrowed | The refusal of a body on stop and mkdir (about 30 lines); the reader of captured output that repeats the file code (about 75 lines); the dead header parameter, the hand-written line reader and the import rule test in the client (about 25 lines and a test); the runner that runs a command without its lock (6 lines, and the failure becomes loud). | Each is small. They are worth taking only when the code near them is changed anyway. |

### 4.2 Decided for a milestone that is not built

| # | Mechanism | Found by | After refutation | The simpler form | What is lost |
|---|---|---|---|---|---|
| S17 | A runner asks systemd over D-Bus for a scope of its own (ADR 0036, M7) | B, R | Stands, twice | Ship the unit file with `KillMode=process`. The experiment measured it: runner and command survived a restart, a stop and a kill in all six rows. No code, no dependency, no record fields, no wait of up to five seconds, no extra round trip for every command. | Safety under a unit that someone else wrote without the line, and a warning in the journal at each stop. |
| S18 | After a replaced client CA, each open connection is checked and only those the new CA does not cover are closed (ADR 0038, M5) | B, R | Stands, twice, in two strengths | Close every connection when the client CA changes; everything a client does resumes by offset, cursor or a repeated wait. Saves the stored certificates and the check per connection. The stronger form: a new CA governs new handshakes only, and cutting a client off is a restart of the agent. | The first form: clients the new CA still covers reconnect once. The second form breaks the second sentence of SEC-6, which was added together with the record. |
| S19 | Self-update as a handover inside the agent (ADR 0013, M8) | R | Undecided | Prototype first, which `plan.md` already says. The experiment measured that the handover as written never completes under a systemd unit of the usual type. | Needs a prototype on both targets, then a decision whether OPS-2 may stop prescribing that the agent starts the new version itself. |
| S20 | The follow cursor in the query string, with a request body to be added beside it (Q65, M4) | R, F | Narrowed | One `POST /v1/follow` with patterns and cursor in a JSON body, in place of the query form. Closes Q65 with less code than the plan has. | Following with a plain `GET`. Whether the cursor stays compressed is contested: one refuter would drop it (12 lines and a limit), the other keeps it because every group of frames repeats the cursor. |

### 4.3 Contracts fixed before a consumer exists

| # | Mechanism | Found by | After refutation | Proposal |
|---|---|---|---|---|
| S21 | Records change only by adding fields; the encoding of a request never changes; the cursor only grows; fixtures of a state directory and a cursor per released version (ADR 0009, ADR 0027, ADR 0033, Q67, M4) | B, P, R | Stands once, narrowed twice | Until the first agent is deployed the rules bind nothing: there is no release and no tag. Drop the fixture item from M4 and stop treating the three rules as standing constraints. They return with the first deployed version (M7), not with self-update: finished records are kept 30 days, so the next version reads them whatever an update does. Whether the format fields themselves go now is contested and worth about 35 lines; keep them. |
| S22 | The `client` package held to rules of a public library: no dependency, comments about later agent versions | F | Narrowed | Its only importers are the acceptance suite and one experiment. Keep the package; it is the test driver that QA-1 needs. Do not spend on its public surface until someone outside the module imports it. |
| S23 | The systemd experiment program in the repository, built and checked for every target (3,502 lines, more than any package that ships) | B, R | Narrowed, twice | Remove the stand-ins for designs that are not built (handover, rights, scope: about 2,000 lines and the D-Bus module). Keep the restart experiment until an acceptance case runs the agent under a unit, because it is the only repeatable measurement of REL-4 under a service manager. |

### 4.4 Contested or refuted

| # | Mechanism | Outcome | Why |
|---|---|---|---|
| S24 | `follow=true` on file content, beside `GET /v1/follow` | Stands once, narrowed once, refuted once | `GET /v1/follow` starts every file at offset 0. `follow=true` is the only way to follow a large log from a chosen position, which LOG-1 and LOG-2 ask for. It can go (110 lines) once `/v1/follow` accepts a start position, for example from the end. |
| S25 | Comparing the content of a repeated `request_id` (the fingerprint and status `409`) | Stands once, narrowed twice in opposite directions | Without it, a request for another command under a used ID is answered with the earlier process and the new command never runs, silently. The comparison is 13 lines. Keep it. What is excess is the rule that the encoding never changes (S21) and the treatment of spelled-out defaults, which already produced a quirk: an empty `env` against none is answered `409`. |
| S26 | `requireJSON` on the start request | Stands once, narrowed once | ADR 0034 itself says the check is not needed while the `Origin` check holds. The other refuter keeps its 12 lines as a second guard on the one request that runs a command, for a browser too old to send `Origin`. Low value either way; keep. |
| - | A process ID chosen by the client in place of `request_id` and its map | Refuted | List order and `after` rest on IDs the agent makes (ADR 0039), and file names differ in case rules between the targets. |
| - | The probe for a Windows job after a runner start | Refuted | The lighter test is wrong where jobs nest. The only real cut is to drop the warning whole. |

## 5. Requirements

**REL-4 is a "should" and carries the largest block of the design.** Without
it the agent is the parent of every command, and a restart of the agent
reports its processes as interrupted. The runner role, `internal/detach`,
the lock, control files, the verdict, settling on read and their tests go
with it: one reader counted about 600 lines of code and 1,500 lines of
tests for the parts that exist only for it, and that leaves out ADR 0036 and
the open questions Q47, Q58, Q66, Q67 and Q72. Two things argue for keeping
it. It is built, tested and near minimal for what it does. And PROC-6 says a
deadline holds while the agent is not running, which needs something that
outlives the agent in any case. The proposal is not to drop it but to have
the owner own it: confirm that an agent restart while a test runs happens in
practice, and then write REL-4 as a "must" so that the design no longer
rests on a preference.

**Requirements that were written from a decision cannot test that
decision.** The second sentence of SEC-6 was added in the same commit as
ADR 0038, and SEC-9 cites ADR 0034. S18 turns on exactly that sentence.

**Requirements that prescribe a mechanism instead of a need.** PROC-10 (a
script file), OPS-2 (the agent starts the new version itself), CONN-2 and
CONN-3, PROC-7. For PROC-10 the mechanism is backed by limits of the
operating systems. For OPS-2 it is not, and the experiment measured that the
prescribed handover does not complete under a common unit type (S19).

**Requirements whose wording produced a second mechanism.** LOG-2 says "the
same access" as for captured output; read strictly it is what supports a
second way to follow a file (S24). FILE-1 says nothing about atomic
replacement, owners or links; the upload path decided all three by itself
(S13). One sentence in each would settle the reading.

**CONN-3 repeats what exists.** A controller that receives the startup
notification can run the same command as a tracked process. The time limit,
the output cap and the failure report are extra surface for M9.

**PERF-1 still has no targets**, so no limit in the design can be held to a
number. The earlier review said the same.

## 6. Short commands

The owner asked during this review: a controller also runs preparation
commands that are not tests, such as creating a symbolic link. Does each of
them start a full runner, and is a second kind of command worth supporting?

**What one trivial command costs today.** Every start takes the same path: a
process directory with six files (seven with a script), three or four
flushes to disk, and a detached runner, which is the agent binary started a
second time (12.4 MB resident on macOS when last measured). No polling
interval lies on the path of a command that ends by itself: the agent is
woken when its runner exits.

Measured for this review with a locally built agent in developer mode, 40
runs each, macOS on ARM64, loopback:

| Command | Start answered | Outcome known | The same command started plainly |
|---|---|---|---|
| `argv: ["/usr/bin/true"]` | 9 ms | 31 ms (90th percentile 35 ms) | 2 ms |
| `script: "true"` | 14 ms | 35 ms (90th percentile 39 ms) | |

The directory is about 12 KB on disk and stays for 30 days unless the client
removes it. macOS says little about production: Windows starts a process
more slowly, and a virus scanner may read the binary at each start.

**All five readers answered the same way, without seeing each other: do not
add a second kind of command.** A path without a runner needs its own answer
for the outcome, a stop, a deadline, captured output and an agent restart.
A client whose connection breaks after `ln -s` could not learn whether it
ran, and PROC-2 says every command is tracked. The path would save one
process start and six small files.

**Cheaper answers on the one path.**

- Several preparation steps in one script are one runner and one record
  (PROC-10).
- A helper in `client` that starts, waits, reads the output and removes the
  process: about 40 lines, nothing changes in the agent. The removal matters
  most, because the records of many small commands are what make the list
  long.
- Optionally a start request that waits for the end, which saves a round
  trip.
- Not a file operation per preparation step. The non-goals send such work to
  the operating system's tools.

**What would change this answer:** a measurement on Windows 10 that shows a
start costing a large part of a second. That measurement belongs to M7 and
to the PERF-1 targets. This is Q75 in `design.md`.

S17 bears on this as well: ADR 0036 would add a D-Bus round trip and a scope
unit to every command, trivial ones included.

## 7. Records and working method

- **Volume.** 39 records and about 3,100 lines, against about 11,000 lines
  of shipped code. Four records restate one requirement each (0001, 0004,
  0007, 0011). Three are a convention or one line of code (0021, 0024,
  0037). Three are API specifications that `api/openapi.yaml` and
  `docs/api.md` also carry (0031, 0032, 0033).
- **One rule in four places.** A typical rule is in its record, in section 4
  of `design.md`, in the project instructions and in a code comment. A
  change must touch all four, and the earlier review found that about a
  quarter of the checkable claims in the records had drifted from the code.
- **Standing rules.** The project instructions hold about 30 sentences of
  the form "do not" or "never". Each is a place where the design is easy to
  break. Some are facts of Windows. Findings S1, S2, S21 and the items they
  touch would retire about eight.
- **Questions.** Section 6 of `design.md` has 74 question numbers, 24 open.
  The resolved list repeats section 4 and the index of records. Q47, Q52,
  Q54 and Q72 are the same item, "not measured on a real machine", and
  belong in one checklist for M7.
- **Where mechanisms come from.** Several questions and the mechanisms that
  answer them (Q55 to Q71) came from the project's own review, not from a
  user or from a failure in use. The first controller (M6) is the cheapest
  test of which of them matter.

## 8. The baseline against what was built

The baseline is the design of a reader who saw only the requirements. It is
kept here in outline because the agreement is the main evidence that the
core is sound.

**The same in both:** one binary with an agent role and a runner role; a
runner per command, detached, as the command's parent; a lock as liveness;
a stop request as a file polled every 250 ms; output written straight to
files; a waiting request; following by polling with file identity and a
cursor; upload by rename; one configuration file; refusal of browser
requests by `Origin` and `Host`; no file notifications, no database, no
socket between agent and runner.

**Where the built design is lighter:**

- The process tree on Linux is the process group only; the baseline has a
  child subreaper and a repeated walk of `/proc` (Q51 is open on this).
- No handshake between agent and runner; the baseline has an inherited pipe.
- Nobody forces captured output to disk; the baseline does so once a second.
- The agent keeps no cache of records; the baseline rebuilds one at start.

**What the baseline left out on purpose, and the built design has:** a boot
identity (kept, section 3), record format versions (S21), limits on
connections (S1), systemd scopes (S17), a check per connection when a CA is
replaced (S18), and a lighter kind of command, which neither has.

**Where the baseline was naive:** it would have had the two silent losses in
following that the earlier review reproduced (F6, F7), and it reports every
lost runner as interrupted without telling a reboot from a lost runner,
which misreports a process that was accepted but not yet recorded as
started.

## 9. Seen in passing

Nothing is open here. The one item was a defect and is fixed.

**Fixed since the review.** The runner starts the command and then records
that it started (`internal/runner/runner.go`, `outcome`). A runner that is
killed between the two, with no reboot, leaves the state `accepted`. The
agent gave such a process the outcome `start_failed`, which says that the
command did not run, although it may have. The agent did so in two places:
when it found a process without a runner, and when a runner it had started
ended without recording an outcome. Tests that place an `accepted` process
without a runner in the store showed both. A process whose runner is gone
is now `interrupted` with `runner_lost` whether or not a start is on record
(`internal/tracker/settle.go`, `verdictForLostRunner`;
[ADR 0029](adr/0029-runner-lock-and-control-files.md)).

## 10. Recommendations

In order of what they free up. Each is a proposal, and each needs the
owner's answer before anything changes.

1. **Decide REL-4** (section 5). Recommended: keep it and make it a "must".
   Everything else in the process design follows from this answer.
2. **Remove the stall guard and the connection limit (S1) before M5.**
   Mutual TLS is built on top of the server, and ADR 0037 and ADR 0038 both
   lean on these two. Removing them afterwards costs more. ADR 0035 would be
   superseded; whether HTTP/1.1 only stays is then a small separate
   question.
3. **Replace ADR 0036 with a unit file that carries `KillMode=process`
   (S17)**, and remove the stand-in experiments and the D-Bus module (S23).
4. **Simplify ADR 0038 to "a changed client CA closes every connection"
   (S18).** It meets SEC-6 as written.
5. **Suspend the compatibility rules until the first deployed version
   (S21)** and take the fixture item out of M4.
6. **Settle the program lookup (S2).** Recommended: refuse a bare program
   name together with `PATH` in `env`. It is explicit, it is a few lines,
   and no request can run another program than its environment names.
7. **One cleanup slice for the small removals that stand:** S3, S5, S9,
   S10, S11, S12, S14, S15. Leave S7 (it reverses a recent fix for 70
   lines), S8 (labels may be wanted for Q75) and S16 (take them when the
   code near them changes). Decide S6 and S13 separately; each removes a
   behaviour a client could see.
8. **Make M4 smaller:** the cursor moves into a `POST` body and the query
   form goes (S20). With recommendation 5, what is left of M4 is that, the
   error code for a full disk, and the PERF-1 targets.
9. **Lighten the records** (section 7): one place for each rule, the
   resolved questions out of `design.md`, one M7 checklist for the
   "not measured on a real machine" questions, and a record only for a
   decision that had a real alternative.
10. **Adopt the yardstick as a working rule.** A mechanism is built when it
    has a requirement ID or a measured failure of a requirement. A behaviour
    that a reviewer reproduced, with no requirement broken, becomes a
    question for the owner, not a slice.
11. **Short commands (Q75):** keep one path, add the client helper when the
    first controller needs it, and measure a start on Windows 10 with the
    PERF-1 targets.
