# remote-agent — guidance for AI coding agents

## What this is
An agent that runs on a system under test (SUT). It takes work from a remote
controller, runs it on the target machine, watches its health, and reports
status, logs and results back.

**Status:** milestones M0 to M3, M5 and M6 of `docs/plan.md` are implemented. M0 is
the module skeleton, configuration, the agent's log, `GET /v1/agent`, the
client package and the acceptance harness. M1 is running and tracking a
process: the runner, the records on disk, start, list, get and wait, and
reading captured output. M2 is stopping a process and its tree, deadlines,
leftover child processes, settling what an earlier agent or boot left
behind, the boot identity and boot mode, and removing processes on request
and by age. M3 is file access and log following: reading with resume,
writing, describing, listing, checksum, removal, a directory as one archive,
and following several files through rotation with a cursor. Three M4
contracts are built. The list of processes
is answered in pages (ADR 0039), a full disk has its own error code
(ADR 0012), and start and lookup can wait and return output (ADR 0043).
M5 has mutual TLS, credential replacement and representative acceptance
cases in both modes. Hosted PERF-1 results cover transfers in both modes,
fresh TLS requests, handshakes and agent credential loading. M6.1 runs a
tracked command from Python and retrieves its output. M6.2 follows live
captured output and application logs (ADRs 0045 and 0046). M6.3 uploads individual files
and resumes downloads from Python (ADR 0045). M6.4 recovers commands
across agent restarts and exercises the Python controller against a
restarted HTTPS agent (REL-4, ADR 0045). M6.5 evaluated the API and
settled the scope of a future supported Python client (ADR 0021).
M6.6 waits without retrieving output and collects it after recording
the outcome in default mode (Q86, ADR 0045). M4 remains
open for representative measurements and targets (ADR 0044).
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
- A slice that changes code follows the slice skill. Always have an
  independent agent review the design and acceptance criteria before
  implementation begins (slice step 1). Resolve the findings before
  writing implementation code or handing off the brief. After implementation, check
  and simplify the change, then request a separate independent review
  of the final code before opening the pull request.
  - Codex uses `$slice` and `$pr-checks` under `.agents/skills/` and
    `.codex/agents/slice-implementer.toml`. Run the global `$simplify` skill
    after implementation checks and before independent review (slice step 5).
  - Claude uses `/slice` and `/pr-checks` under `.claude/skills/` and
    `.claude/agents/slice-implementer.md`, with `/simplify` and `/code-review`.
- A session that opens a pull request, or pushes to one, waits for its
  checks itself with the pr-checks skill. The skill uses a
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
- `docs/architecture.md` explains command supervision and recovery.
- `docs/api.md` guides HTTP clients through execution, recovery and streaming.
  Use `api/openapi.yaml` for the shipped contract and accepted ADRs for decisions.
- `docs/configuration.md`: reference for the command line, every setting and
  the files the agent writes. Update it in the same change as a setting.
- `docs/plan.md`: milestones, in build order.
- `docs/experiments/`: what was measured, one document per experiment.
  [The systemd measurements](docs/experiments/2026-12-systemd-unit.md)
  include the source commit for all experiments (ADR 0040, Q66, Q72).
  The runner asks systemd for nothing.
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
- Take the agent lock before opening logs or reading process records and
  keep it out of runners so replacement can proceed (ADR 0049).
- Order and prune `agent-<sequence>.log` by numeric sequence across starts.
  Text order fails beyond six digits and the machine clock can move
  backwards (ADR 0020).
- The process packages, from the disk upward: `process` (the records in a
  process directory, and reading a process from them), `runner` (the runner
  role: starts one command and records what happened), `detach` (starts a
  runner so that it outlives the agent, ADR 0025), `tracker` (what the agent
  does with processes: start, repeat, list, wait, output, stop, settle,
  remove). Disk records establish process history. In memory, `tracker`
  indexes requests, tracks launches and protects recovery decisions.
- Bind commands to the inspected serving instance at construction. Never
  fill in or refresh the ID on a retry, even in the harness. Recovery of a
  retained request depends on its original fingerprint (ADR 0053).
- Track unambiguous request IDs and keep startup recovery protections
  fixed for the life of the tracker. A successful reread at expiry cannot
  establish that removal is safe (ADR 0027). Whenever `Tracker.mu` is free,
  every indexed ID names a stored process. Change both in one step
  under that lock, as `withdraw` does for a removal.
- Reserve a readable request ID even when other fields or records prevent
  loading the process. Clean abandoned `.creating` directories only at
  startup because an age sweep races active preparations (ADR 0027).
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
- The HTTP server is built by `server.NewServer` (ADR 0042). Do not give
  it a read or write timeout for a whole request: transfers, waits and
  follows are long on purpose. The agent does not end a transfer that
  stands still and does not limit open connections; do not add either
  without a requirement.
- The agent speaks HTTP/1.1 only, under TLS as well (ADR 0037). Go's HTTP
  server offers HTTP/2 by itself once it serves TLS, so serving TLS takes a
  deliberate step to keep it off. Developer mode and TLS then speak one
  version, and what the acceptance suite shows in one holds in the other.
  Do not offer HTTP/2 without a new decision.
- Use `failFile` only for client file operations. A missing state file
  can be an agent failure, while a missing client path is `file_not_found`.
  `fail` returns `disk_full` for a full disk and `internal` for other
  unclassified failures. It logs and returns the error text for both (ADR 0012).
- Open a file that a client names with `files.Open`, never with `os.Open`.
  On Windows `os.Open` keeps the owner of the file from renaming and
  removing it for as long as the agent has it open, which breaks log
  rotation. Captured output in a process directory is the agent's own and
  is opened the plain way.
- Use `fileio.ReadFile` for process JSON records and `listen.json` because
  a Windows rename can expose the new name while it still holds delete
  access ([measurement](docs/experiments/2026-12-stop-publication.md)).
- Rename the completed upload over the requested path, even for a symbolic
  link. Follow the link only to check the file type and inherit permission
  bits, owner and group where permitted (`files.Write`, ADR 0032).
- A followed file is known by its identity (`files.Identity`), not its name.
  Following is polling on purpose (ADR 0033): do not add file notifications
  without a new decision.
- The follow cursor (`internal/follow/cursor.go`) carries a version. Until
  the first deployed version its content may change freely, because no
  client holds a cursor (ADR 0021). From then on it is a contract with
  every client that holds one. Add only fields safe to ignore and lose
  because older agents drop them when reissuing a cursor (ADR 0033).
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
  whose cost grows with everything the machine has run. Count a match
  deferred for the byte budget against the scan bound but keep the
  continuation before it (ADR 0039).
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
- Preserve a recorded final outcome across reboot (ADR 0003). A process
  whose runner is gone without a final outcome is `interrupted`, even
  without a start record (`internal/tracker/settle.go`, ADR 0029).
  A missing start record cannot rule out execution because the runner
  records the start after it starts the command.
- The agent asks a runner to act by writing a file into `control/` of the
  process directory; the runner polls for it. The first request stands.
- A process reports a stop from the stop request on record, whether or not
  a runner took it up and also once it has finished (`completeStop` in
  `internal/process/process.go`, ADR 0031). After the command has ended by
  itself the runner looks neither for a stop request nor at the deadline:
  leftover processes keep the grace period that began at the exit. Do not
  make a stop end them sooner without a new decision.
- A Linux command cgroup can outlive its process history. Publish
  ownership before placement and verify release under the runner lock
  before withdrawal or expiry (ADR 0052, `internal/cgroup`).
- Recheck outstanding Linux work at admission under `Tracker.mu` then
  `cgroupMu`. Exclude agent-held runner locks from liveness checks and
  never infer readiness from a previous response (ADR 0052).
- Pass containment explicitly to every runner. Never retry a failed cgroup
  placement with process groups. Portable Linux tests that require no
  delegation must leave the shipped unit and default-selection tests
  exercising their real defaults (ADR 0051).
- The runner finds a program named without a directory in its own `PATH`,
  which is safe only because the agent refuses a start request that names
  its program that way and sets `PATH` in `env` (or `PATHEXT` on Windows):
  do not remove or loosen that refusal (`internal/process/program.go`,
  ADR 0027).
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
- Only the runner compares `runner_version` with its own build. A
  replacement agent must read retained records and recognize repeats
  across release changes (ADR 0009). Run compatibility tests against
  [saved fixtures](acceptance/testdata/processes/README.md) so writer
  changes cannot hide reader regressions (ADR 0021).
- The runner is the same binary, started as `remote-agent runner
  --process-dir <dir> --containment <mechanism>`. Until the first deployed
  version the records may change freely (ADR 0021). From then on they are a contract between
  versions of the binary and change only by adding fields; `docs/plan.md`
  holds the step that freezes them, in M7. Add each deployed fixture set
  in a new directory so older readers and writers cannot drift together
  unnoticed ([deployment checklist](docs/state-compatibility.md)).
- `client/`: the public Go client. Its only local import is `internal/tlsfiles`.
- When adding an acceptance case, run it in both modes if it exercises
  a distinct transport behavior that lacks dual-mode coverage (ADR 0022).
- `acceptance/`: the black-box suite. It uses `client` and the documented
  files only and never imports `internal/`; a test enforces it. Each case
  calls `covers` with the requirement IDs or ADRs it checks. The transport
  checks responses against the API description and refuses unlisted fields.
  Cases that write directly to a connection apply the same check. Follow
  frames are checked line by line as a case reads them.
  The suite builds `acceptance/testprog` next to the agent. Cases run it
  as a tracked process so they need no shell or system tool to behave
  the same on every operating system.
- The [portable suite](acceptance/bundle/README.md) runs ordinary cases
  without Go or a checkout (ADR 0022). Keep source-only checks in the
  builder's explicit file list and out of `acceptance_bundle` builds.
- Keep disruptive controller cases on the host behind `!acceptance_bundle`.
  Only the host can retain observations if the guest never returns (ADR 0047).
  Keep forced restart opt-in separate from rehearsal and never retry an
  ambiguous disruption or agent launch. Either may already have taken effect.
  For guest non-return, finalize the host verdict before any separate
  restoration so the case can finish without the guest (ADR 0022).
- `python/`: the typed Python client (ADR 0054). Use the root uv workspace
  lock for all Python projects. Run the [client checks](python/README.md#development)
  including `PYTHON_CLIENT_INTEGRATION=1 go test -count=1 -run '^TestPythonClient$' ./acceptance`
  from the repository root. The consumer and both examples must use the same
  installed wheel because workspace imports can hide packaging failures.
  Go's test cache does not track the Python sources.
- `examples/workload/`: the standalone executor and Python framework
  share event fixtures (ADR 0055). Run the [example checks](examples/workload/README.md)
  with Go available so the Python tests can build the real executor.
- `examples/controller/`: Python 3.14+ consumer of the client and HTTPS
  contract (ADR 0045). Run `make all` at the repository root or follow
  the example README for controller-only checks. Use
  public client operations except for the single-response inspection
  helper, which preserves unknown fields (ADR 0054).
- Keep Linux REL-4 tests opt-in on disposable hosts. Install the shipped
  unit with only an `ExecStart` override for root. Only the ordinary service
  also overrides `User` and `Group`. Never supply delegation or restart
  policy in the fixture (ADRs 0040 and 0048). Clean up surviving commands
  even when the unit is inactive.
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
- `client` imports only the standard library and `internal/tlsfiles`, which
  itself imports only the standard library (ADR 0021).
- Run `go mod tidy -diff` to check module files. Follow the
  [dependency update guide](docs/dependencies.md) for Renovate PRs.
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
  directory. Outside developer mode it requires a configuration file
  and credentials for mutual TLS (SEC-8, `docs/configuration.md`).
- Format with `gofmt`. Exported identifiers have doc comments.
- Keep `go fix` without a suggestion: `go fix -newexpr=false -diff ./...`
  prints nothing when there is none, and without `-diff` it applies them. It
  looks only at the files of one target, so run it with `GOOS=windows` and
  `GOOS=linux` as well when a change touches files behind build tags. The
  `newexpr` fixer stays off: it would replace `client.Seconds` and helpers
  like it with `new(int64(n))` at every call.
- `go.mod` names the exact Go release, patch level included, and CI installs
  that release. Raise it there when a new release is adopted.
- Keep the govulncheck targets aligned with the CI cross-build matrix.
  Include new command entry points reached through reflection in the
  shipped scan ([ADR 0024](docs/adr/0024-dependencies-and-cgo.md)).
- Preserve version markers in the squash subject. Each main commit
  increments the patch unless the subject contains `(MINOR)` or `(MAJOR)`
  ([ADR 0054](docs/adr/0054-python-client.md)).
- Add each required CI job directly to `check.needs` in
  `.github/workflows/ci.yml` because the gate sees only direct dependencies
  ([ADR 0022](docs/adr/0022-acceptance-harness.md)).
- Hosted CI is `.github/workflows/ci.yml`: vet and test on Linux (x86-64 and
  ARM64) and Windows (windows-2022 and windows-latest), once without cgo
  and once with the race detector, a
  cross-build of every target with `go fix` checked for each, a check
  that every file is formatted with `gofmt`, and a check that no tracked
  file is a binary or larger than 1 MB. The suite does not run on a
  hosted macOS machine: those are at times unavailable, and a run that fails
  for that hides the runs that fail for a reason. CI builds and vets
  darwin/arm64 only, so run the suite locally on macOS before pushing. The
  Ubuntu jobs must verify delegated tests under both accounts and standalone
  tests under an ordinary account denied cgroup creation, checking for
  survivors before service teardown (ADR 0051). The Windows jobs run the
  disposable mounted-volume probe described in the
  [M7.19 experiment](docs/experiments/2026-12-directory-traversal.md)
  and then set the system clock to check that boot identity stays fixed.
