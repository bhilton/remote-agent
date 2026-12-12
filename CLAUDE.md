# remote-agent — guidance for AI coding agents

## What this is
An agent that runs on a system under test (SUT). It takes work from a remote
controller, runs it on the target machine, watches its health, and reports
status, logs and results back.

**Status:** milestones M0 to M3 of `docs/plan.md` are implemented. M0 is
the module skeleton, configuration, the agent's log, `GET /v1/agent`, the
client package and the acceptance harness. M1 is running and tracking a
process: the runner, the records on disk, start, list, get and wait, and
reading captured output. M2 is stopping a process and its tree, deadlines,
leftover child processes, settling what an earlier agent or boot left
behind, the boot identity and boot mode, and removing processes on request
and by age. M3 is file access and log following: reading with resume,
writing, describing, listing, checksum, removal, a directory as one archive,
and following several files through rotation with a cursor. Everything after
M3 is design only, except for the first item of M4: the list of processes
is answered in pages (ADR 0039). For M5, mutual TLS, the two decisions that
come before the code are made (ADR 0037, ADR 0041) and nothing is built.
The design is in `docs/design.md`, and decisions are recorded in
`docs/adr/`.

## Hard rules
- **Keep the project vendor-neutral.** Do not put employer names, internal
  product or system names, codenames, internal hostnames, URLs or ticket
  references in code, docs, comments, test data or commit messages. Write any
  requirement that comes from a specific environment in generic terms
  (for example "the controller" or "a test farm").
- No secrets, credentials or real machine names in the repo.

## How we work
- One session per topic. Each session ends with its result written into the repo.
- A mechanism is built for a requirement in `docs/design.md`, for a contract
  the agent has promised (`api/openapi.yaml`), or for a failure of one of
  those that was measured or reproduced. A behaviour that a review
  reproduced without a requirement or a contract being broken is put to the
  owner as a question: does a requirement change? It is not built until one
  does. A slice names the requirement IDs it serves. The reason is in
  `docs/review-2026-12-simplicity.md`, section 2: several mechanisms were
  built as answers to review findings that broke no requirement, and were
  later judged to be excess.
- A slice of work that changes code follows `.claude/skills/slice/SKILL.md`
  (`/slice`): the session designs and writes the contract, the
  `slice-implementer` agent (`.claude/agents/slice-implementer.md`) writes
  the code from a brief, and the session then checks the result, runs
  `/simplify`, runs `/code-review`, and opens the pull request. The review
  comes last because nothing that changes after it has been reviewed.
- A session that opens a pull request, or pushes to one, waits for its
  checks itself with `.claude/skills/pr-checks/SKILL.md` (`/pr-checks`): a
  script that runs in the background, listens for events instead of polling,
  and ends when no check is pending. The session then reports the result
  and, when every check passed, asks the owner whether to merge. Nothing is
  merged without that answer, and nothing enables auto-merge.
- When a design question is settled and the decision had a real
  alternative, add an ADR (`docs/adr/NNNN-title.md`, from
  `docs/adr/0000-template.md`) and update `docs/design.md` to match. A
  decision that restates a requirement or has no alternative goes into
  `docs/design.md` only. A change to a decision amends its record in place;
  a record is superseded only when the decision is reversed. Without this
  the records grow faster than the code and drift from it.
- A rule goes into this file only when it is a trap that someone changing
  the code would step into. It states the rule in a sentence and points to
  the record for the reason, so that the reason is kept in one place.
- Track open questions in the "Open questions" section of `docs/design.md`
  until they are resolved.
- Keep this file up to date as the stack, build commands and conventions are
  decided.

## Where things are
- `docs/design.md`: requirements, settled architecture points, open questions.
- `docs/adr/`: one record per decision. A "proposed" record is not yet agreed.
- `docs/architecture.md` and `docs/api.md`: drafts under review. Do not treat
  them as decided until the matching ADR is accepted. For endpoints that
  exist, `api/openapi.yaml` is the reference.
- `docs/configuration.md`: reference for the command line, every setting and
  the files the agent writes. Update it in the same change as a setting.
- `docs/plan.md`: milestones, in build order.
- `docs/experiments/`: what was measured, one document per experiment.
  Measurements, not decisions. `2026-12-systemd-unit.md` is the agent under
  a systemd unit: with default settings a restart of the unit ends every
  runner, with `KillMode=process` in the unit file runners and commands
  survive, and systemd ends the successor of a handover (ADR 0040, Q66,
  Q72). The runner asks systemd for nothing.
- `docs/review-2026-12-after-m3.md`: the review after M3. Findings and
  proposals, not decisions. Its confirmed defects (F1 to F12) are open until
  fixed; section 4 lists the ones that are. Its questions are Q56 to Q69 in
  `docs/design.md`.
- `docs/review-2026-12-simplicity.md`: the review for excess, made before
  M4 was continued. Findings and proposals, not decisions. Its findings are
  S1 to S26, and section 10 lists what it recommends, in order. Section 3
  lists the heavy mechanisms that were tested and found necessary; do not
  propose removing one of those without new evidence.

## Where the code is
- `cmd/remote-agent/`: the binary. `internal/cli` holds its command line,
  built on kong.
- `internal/`: one package per concern. `config` (ADR 0019), `agentlog`
  (ADR 0020), `state` (paths and files in the state location), `server` (the
  `/v1` handlers), `agent` (wires them together), `buildinfo` (the version),
  `boot` (the boot identity and boot mode of each operating system,
  ADR 0023).
- The agent's log files are ordered by the sequence number in their names,
  which continues across agent starts (`internal/agentlog/fileset.go`,
  ADR 0020). Do not order or prune them by the start time in the name or by
  modification time: both come from the clock, which a system under test
  can set back (ADR 0023).
- The process packages, from the disk upward: `process` (the records in a
  process directory, and reading a process from them), `runner` (the runner
  role: starts one command and records what happened), `detach` (starts a
  runner so that it outlives the agent, ADR 0025), `tracker` (what the agent
  does with processes: start, repeat, list, wait, output, stop, settle,
  remove). The agent keeps no process state in memory; `tracker` reads the
  records on every request.
- The one thing `tracker` does keep in memory is which process a
  `request_id` belongs to. Whenever `Tracker.mu` is free, every entry names
  a process that is in the store: change the store and the entry in one step
  under that lock, as `withdraw` does for a removal.
- The file packages: `files` (what a file request does on disk: open, stat,
  list, read, write, remove, checksum, archive; ADR 0032) and `follow`
  (following several files by pattern, the cursor, and following one file;
  ADR 0033). Neither knows HTTP; `server` turns their errors into statuses
  with `files.KindOf`.
- The agent refuses requests that a browser sends for a web page
  (`internal/server/guard.go`, ADR 0034). A handler that reads a JSON body
  calls `requireJSON` before it reads; without it a page can send that
  request as a form. Do not add a response header that grants a page access
  (`Access-Control-Allow-Origin` and the like) without a new decision.
- The HTTP server is built by `server.NewServer`, with its limits
  (ADR 0035). Do not give it a read or write timeout for a whole request:
  transfers, waits and follows are long on purpose. A stalled transfer is
  ended by a deadline that is set again for each read of a request body and
  each write of a response (`internal/server/stall.go`). The guard sets no
  read deadline once a request body is complete or closed: the server then
  watches the connection for a client that goes away, and a read deadline
  would end that watch and cancel a request that is only waiting. The
  comment at the top of that file lists the rules; each has a test.
- The agent speaks HTTP/1.1 only, under TLS as well (ADR 0037). Go's HTTP
  server offers HTTP/2 by itself once it serves TLS, so serving TLS takes a
  deliberate step to keep it off. The limit on open connections and the
  stall guard both rest on a connection that carries one request at a time.
  Do not offer HTTP/2 without a new decision.
- The agent has at most `connections.max_open` connections open at a time
  (`internal/server/connlimit.go`, ADR 0035). At the limit it stops
  accepting, so further connections wait in the operating system's queue.
  Do not answer them with a refusal instead without a new decision. A
  connection gives its place back when it is closed, once; the HTTP server
  closes every connection it was given, so nothing else has to. The wrapper
  around a connection hides every method that `net.Conn` does not list, so
  it passes on `CloseWrite`, which the HTTP server uses to end a response
  before it closes a connection with an unread request body.
- An error that a handler does not know is the agent's own failure
  (`fail` in `internal/server/respond.go`): its text goes to the agent's log
  and never into the response, because it names files inside the state
  location. An error that a client causes gets a code of its own or
  `invalid_request`; do not let one fall through to `internal`.
- Open a file that a client names with `files.Open`, never with `os.Open`.
  On Windows `os.Open` keeps the owner of the file from renaming and
  removing it for as long as the agent has it open, which breaks log
  rotation. Captured output in a process directory is the agent's own and
  is opened the plain way.
- An upload replaces a file by renaming a new one over it, so a reader never
  finds a part (`files.Write`, ADR 0032). Two things follow from the rename
  and are handled on purpose: an upload to a symbolic link writes the file
  the link leads to, in that file's directory, and the new file is given the
  owner and group of the one it replaces. Do not write in place to keep
  more of the old file.
- A followed file is known by its identity (`files.Identity`), not its name.
  Following is polling on purpose (ADR 0033): do not add file notifications
  without a new decision.
- The follow cursor (`internal/follow/cursor.go`) carries a version. Until
  the first deployed version its content may change freely, because no
  client holds a cursor (ADR 0021). From then on it is a contract with
  every client that holds one: change it only by adding fields, or raise
  the version.
- Every read of a followed file starts at the last bytes that were delivered
  and compares them, in the one read that also asks for new bytes
  (`internal/follow/delivery.go`, ADR 0033). That is how a file that was
  emptied and written again is noticed when its size does not show it. Do
  not split the comparison from the read, and do not take those bytes from
  the file again later: either lets a rewrite pass unnoticed.
- A file that held a followed name only between two looks, or while no
  client followed, cannot be noticed (F8 of the review). ADR 0033 lists
  this and the other things following cannot tell. Do not write "exactly
  once" about following without those limits.
- A list of processes is answered in pages (ADR 0039). One request loads at
  most 1,000 records, whatever the filter, so a page can be short and still
  name a next one. Do not add a way to ask for every process in one answer,
  and do not read on until a page is full: either brings back a request
  whose cost grows with everything the machine has run.
- A new process ID sorts after every ID among the process directories, also
  when the agent starts with a clock that was set back: the ID generator
  starts after the newest of them (ADR 0039). The order of a list and a
  client's `after` both rest on this. Do not take the time part of an ID
  for the time of acceptance; `accepted_at` holds that.
- A runner holds an operating system lock on `runner.lock` for as long as it
  lives (ADR 0029). That lock is the only test of whether a runner is alive:
  do not add one that compares process IDs. The agent writes an outcome for a
  process only while it holds that lock itself, and it does so at start and
  whenever it reads a process it did not start.
- A process whose runner is gone is `interrupted`, whether or not a start is
  on record (`verdictForLostRunner` in `internal/tracker/settle.go`,
  ADR 0029). Do not take a missing start record for a command that did not
  run: the runner records the start after it starts the command.
- The agent asks a runner to act by writing a file into `control/` of the
  process directory; the runner polls for it. The first request stands.
- A process reports a stop from the stop request on record, whether or not
  a runner took it up and also once it has finished (`completeStop` in
  `internal/process/process.go`, ADR 0031). After the command has ended by
  itself the runner looks neither for a stop request nor at the deadline:
  leftover processes keep the grace period that began at the exit. Do not
  make a stop end them sooner without a new decision.
- The runner keeps the command's tree in a process group on Unix and in a job
  object on Windows (`internal/runner/tree_*.go`, ADR 0014).
- When a request's `env` sets `PATH` (or `PATHEXT` on Windows), the runner
  looks up a program named without a directory itself, in the command's
  environment (`internal/runner/lookpath*.go`, ADR 0027). Do not change the
  runner's own environment to let `exec.LookPath` do it: that environment is
  shared by every goroutine and test.
- On Windows a process stays in the numbers its job reports
  (`ActiveProcesses`, and the number of assigned processes), and at times
  in the job's list of members, for a moment after it has exited and the
  wait for it has returned. `tree.count` therefore takes the members from
  the list and asks each whether it has exited. Do not take a number of the
  job for the processes a command left behind.
- Tests of `runner`, `tracker` and `detach` start real processes, and the
  test binary plays them itself (an environment variable selects the part).
  A test that leaves a process behind waits for it with
  `internal/testproc`, or Windows cannot remove the test binary afterwards.
- The runner is the same binary, started as `remote-agent runner
  --process-dir <dir>`. Until the first deployed version the records may
  change freely (ADR 0021). From then on they are a contract between
  versions of the binary and change only by adding fields; `docs/plan.md`
  holds the step that freezes them, in M7.
- `client/`: the public Go client. Standard library only; a test enforces it.
- `acceptance/`: the black-box suite. It uses `client` and the documented
  files only and never imports `internal/`; a test enforces it. Each case
  calls `covers` with the requirement IDs or ADRs it checks. Every request
  goes through a transport that checks the response against the API
  description, with unlisted fields refused; the frames of a follow response
  are checked line by line as a case reads them. `acceptance/testprog` is the
  program the cases run as a tracked process; the suite builds it next to
  the agent, so cases need no shell or system tool to behave the same on
  every operating system.
- `experiments/systemd/`: the program behind
  `docs/experiments/2026-12-systemd-unit.md`. It installs system units and
  creates a user, so it runs as root on a machine that can be thrown away:
  the workflow `.github/workflows/systemd-experiment.yml`, on demand and for
  a pull request that changes the experiment or `internal/detach`. Nothing
  that ships imports it. Run it again when how a runner is started changes,
  and put the new tables into the document.
- `api/openapi.yaml`: the API description. Change it in the same commit as
  the endpoint, the client call and the acceptance case.

## Stack, build and test
- Go. Everything that ships is built without cgo, as static binaries
  (ADR 0011). Reach operating system APIs through `golang.org/x/sys` or a
  pure Go wrapper. cgo is allowed for development tooling that never ships,
  such as the race detector (ADR 0024).
- Third-party libraries are welcome when they are robust: mature, maintained
  and widely used (ADR 0024). Check the current release history before adding
  one; do not pick something new or unmaintained. Every module linked into
  the agent or the client is listed in `acceptance/dependencies_test.go`, and
  a new one is added there in the same change.
- Targets: Windows 10 on x86-64, Ubuntu 24.04 on x86-64 and ARM64. macOS is
  best effort (PLAT-2): no system under test is a Mac, and it matters as the
  machine the agent is developed on. Do not let macOS constrain a design; a
  mechanism that only Linux or only Windows has is fine, with a weaker
  fallback on macOS. A number measured on macOS says little about
  production. Code must compile for every target: keep operating system
  specific code behind build tags.
- Module path `github.com/bhilton/remote-agent`, one module (ADR 0021).
- Operating system calls go through `golang.org/x/sys`. A Windows call it
  lacks is loaded with `windows.NewLazySystemDLL`, as `internal/detach` does.
- Never pass the address of a local variable as a `uintptr` to a function of
  `golang.org/x/sys/windows` that takes a buffer as an integer
  (`QueryInformationJobObject` is one). The buffer moves when the goroutine's
  stack grows, and Windows fills memory that is no longer the buffer. Call
  such a function through a lazy procedure's `Call`, which keeps its
  arguments in place, as `internal/runner/tree_windows.go` does.
- Command-line parsing uses `github.com/alecthomas/kong`. No field gets an
  `env` tag: settings never come from the environment (ADR 0019).
- `github.com/getkin/kin-openapi` is used by the acceptance suite only, to
  check every response against `api/openapi.yaml` (ADR 0022). It is still
  v0: read its changelog before raising the version, and rely on
  `acceptance/openapi_check_test.go` to show whether the check still refuses
  each kind of wrong response.
- `client` depends only on the standard library (ADR 0021).
- Check and test everything: `go vet ./...` and `go test ./...`. This includes
  the acceptance suite, which builds the agent and starts its own agents.
- With the race detector: `go test -race ./...`. It needs cgo, which is on by
  default, and a C compiler on Linux and Windows.
- The acceptance suite alone: `go test ./acceptance/...` (ADR 0022). With
  `-short` it skips the cases that listen on every interface, which make a
  desktop firewall ask for permission.
- Cross-build one target: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...`.
  The targets are windows/amd64, linux/amd64, linux/arm64 and darwin/arm64.
- Never commit a build output. `go build` of a single package, run in the
  repository without `-o`, leaves a binary named after the package
  directory in the root; `go build ./...` writes none. `.gitignore` lists
  the names that are known, and CI refuses any tracked file that is a
  binary or larger than 1 MB, whatever its name. A file of that kind that
  is wanted needs an exception by name in the workflow.
- Run an agent locally: `go run ./cmd/remote-agent serve --dev`. It serves on
  `127.0.0.1:8443` and keeps state in `remote-agent-dev` under the temporary
  directory. Outside developer mode the agent refuses to start until mutual
  TLS exists (SEC-8).
- Format with `gofmt`. Exported identifiers have doc comments.
- Keep `go fix` without a suggestion: `go fix -newexpr=false -diff ./...`
  prints nothing when there is none, and without `-diff` it applies them. It
  looks only at the files of one target, so run it with `GOOS=windows` and
  `GOOS=linux` as well when a change touches files behind build tags. The
  `newexpr` fixer stays off: it would replace `client.Seconds` and helpers
  like it with `new(int64(n))` at every call.
- `go.mod` names the exact Go release, patch level included, and CI installs
  that release. Raise it there when a new release is adopted.
- Hosted CI is `.github/workflows/ci.yml`: vet and test on Linux (x86-64 and
  ARM64) and Windows, once without cgo and once with the race detector, a
  cross-build of every target with `go fix` checked for each, a check
  that every file is formatted with `gofmt`, and a check that no tracked
  file is a binary or larger than 1 MB. The suite does not run on a
  hosted macOS machine: those are at times unavailable, and a run that fails
  for that hides the runs that fail for a reason. CI builds and vets
  darwin/arm64 only, so run the suite locally on macOS before pushing. The
  Windows job has one more step, which sets the system clock to show that
  the boot identity does not follow it; that test is skipped everywhere
  else.
