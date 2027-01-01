# remote-agent — guidance for AI coding agents

Remote Agent runs commands on a system under test and reports status,
logs and results to a remote controller. See the [plan](docs/plan.md)
for current work and the [architecture](docs/architecture.md) for
supervision and recovery.

## Hard rules

- **Keep the project vendor-neutral.** Exclude employer names, internal
  product or system names, codenames, internal hostnames, URLs and ticket
  references from code, docs, comments, test data and commit messages.
  Describe environment-specific requirements generically.
- Keep secrets, credentials and real machine names out of the repo.

## How we work

- Keep one topic per session and write the result into the repo.
- Name the [requirement IDs](docs/design.md) each slice serves. Build only
  for a requirement, a [shipped contract](api/openapi.yaml) or a measured
  or reproduced failure of either. If a review finds behaviour that breaks
  neither, ask the owner whether the requirement changes and wait for that
  change before building. See the [simplicity review](docs/review-2026-12-simplicity.md)
  §2. Require new evidence before proposing removal of a mechanism in §3.
- Track unresolved questions in “Open questions” in `docs/design.md`.
  Reviews and proposed ADRs do not settle decisions. Update the design
  when a question is settled. For a real choice, also add
  `docs/adr/NNNN-title.md` from the [template](docs/adr/0000-template.md).
  Restatements and decisions without alternatives need only the design.
  Amend records in place. Supersede them only when reversing a decision.
- Follow the [development workflow](docs/development-workflow.md).
  For code changes use the slice skill. Resolve independent review of the
  design and acceptance criteria before implementation or handoff. Check,
  simplify and recheck the result, then obtain a separate independent
  correctness review before opening a PR.
  - Codex uses `$slice` and `$pr-checks` in `.agents/skills/`, the
    `.codex/agents/slice-implementer.toml` agent and global `$simplify`.
  - Claude uses `/slice` and `/pr-checks` in `.claude/skills/`, the
    `.claude/agents/slice-implementer.md` agent, `/simplify` and `/code-review`.
- If you open or push to a PR, wait for checks yourself with the pr-checks
  skill and report the result. Ask the owner whether to merge only after
  every check passes. Never merge without that answer or enable auto-merge.
- Keep this guide current as tools, commands and conventions change. Add
  only traps a contributor could step into, in one sentence pointing to
  the record that explains why.

## Agent and HTTP server

- Keep one concern per package under `internal/`. Use `github.com/alecthomas/kong`
  for the CLI without `env` tags. Settings never come from the environment (ADR 0019).
  Update [configuration](docs/configuration.md) with each setting change.
  Outside developer mode require configuration and mutual TLS (SEC-8).
- Take the agent lock before opening logs or reading process records.
  Keep it out of runners so replacement can proceed (ADR 0049).
- Order and prune `agent-<sequence>.log` numerically across starts. Text
  order fails beyond six digits and clocks can move backwards (ADR 0020).
- Change [OpenAPI](api/openapi.yaml), the endpoint, the client call and
  the acceptance case in one commit. See the [HTTP guide](docs/api.md).
- Reject browser page requests. Call `requireJSON` before reading a JSON
  body to block form submissions. Headers granting pages access require
  a new decision (`internal/server/guard.go`, ADR 0034).
- Use `server.NewServer` without whole-request read or write timeouts for
  long transfers, waits and follows. Do not end stalled transfers or limit
  open connections without a requirement (ADR 0042).
- Keep HTTP/1.1 only in both modes. Explicitly disable Go's automatic
  HTTP/2 under TLS unless a new decision permits it (ADR 0037).
- Keep HTTP out of `files` and `follow`. Map errors with `files.KindOf` in
  `server`. Reserve `failFile` for client file operations because missing
  state can mean agent failure while a missing client path means
  `file_not_found`. Use `fail` to log and return error text
  for `disk_full` and other unclassified errors (`internal`, ADR 0012).

## Processes and recovery

- Disk records establish history. Bind commands to the inspected serving
  instance at construction. Never supply or refresh the ID on retry, even
  in tests, because recovery needs the original fingerprint (ADR 0053).
- Index unambiguous request IDs. Under `Tracker.mu` change storage and
  index together so every indexed ID names a stored process whenever
  unlocked. Reserve readable IDs even on load failure (ADR 0027).
- Keep startup protections for the tracker's lifetime. A successful reread
  at expiry cannot prove removal safe. Clean abandoned `.creating` directories
  only at startup because sweeps race active preparations (ADR 0027).
- Generate IDs after all existing process directory IDs even after clock
  rollback so `after` remains valid. Use `accepted_at` for time (ADR 0039).
- Always page process lists. Scan at most 1,000 records regardless of
  filter, even if a page is short. Count a match deferred for the byte
  budget but leave the continuation before it (ADR 0039).
- Reject programs named without a directory when request `env` sets `PATH`
  or, on Windows, `PATHEXT`. The runner uses its own path (ADR 0027).
- Run the same binary as `remote-agent runner --process-dir <dir>
  --containment <mechanism>`. Only the runner compares `runner_version`
  with its build. Replacement agents must read records and recognize
  repeats across releases (ADR 0009).
- Hold `runner.lock` throughout runner life. Use that lock alone for
  liveness, never PIDs. Settle at startup and whenever reading a process
  the agent did not start. The agent writes outcomes only while holding
  that lock itself (ADR 0029).
- Preserve final outcomes across reboot. A missing runner without a final
  outcome means `interrupted` even without a start record, since recording
  follows execution (ADRs 0003 and 0029).
- The runner polls `control/` files. The first request stands. Report
  recorded stops even after completion or if never acted on. After natural
  exit ignore stops and deadlines so leftovers retain their grace period
  unless a new decision changes this (ADR 0031).
- Keep the runner independent of systemd ([measurements](docs/experiments/2026-12-systemd-unit.md)).
  Pass containment explicitly. Never retry failed Linux cgroup placement
  with process groups (ADR 0051).
- Publish cgroup ownership before placement and verify release under the
  runner lock before withdrawal or expiry. Cgroups can outlive history
  (ADR 0052).
- Recheck outstanding Linux work at admission under `Tracker.mu` then
  `cgroupMu`. Exclude agent-held runner locks from liveness checks and
  never infer readiness from a previous response (ADR 0052).
- Resolve the Windows application separately from `argv[0]` because
  [relative names can select the runner’s copy](docs/experiments/2027-01-atomic-windows-job.md#executable-lookup-regression-coverage).
- On Windows, job counts and member lists can include exited processes
  even after wait returns. In `tree.count` check each listed member for
  exit before counting leftovers.

## Files and retained state

- Use `files.Open` for client paths so Windows permits rename and removal
  during rotation. Use `os.Open` for agent-owned captured output.
- Use `fileio.ReadFile` for process JSON and `listen.json`. A Windows rename
  can expose the new name while still holding [delete access](docs/experiments/2026-12-stop-publication.md).
- Rename completed uploads over the requested path, including symlinks.
  Follow links only to check type and inherit permission bits, owner and
  group where permitted (`files.Write`, ADR 0032).
- Follow by `files.Identity` and poll. Notifications require a new decision.
  Files present only between polls or with no follower can go unseen.
  Qualify any “exactly once” claim with all limits in ADR 0033.
- On every read compare the last delivered bytes in the same read that
  requests new bytes. Splitting reads or resampling the comparison bytes
  later can hide a truncate and rewrite (`internal/follow/delivery.go`).
- Process records and versioned follow cursors can change freely until
  first deployment. From then on only add fields. Cursor additions must
  tolerate being ignored and lost when older agents reissue them
  (ADRs 0021 and 0033).
- Test against saved fixtures so writers cannot hide reader regressions.
  Add fresh directories for each deployed version following the
  [compatibility checklist](docs/state-compatibility.md).

## Stack, build and test

- Follow [Development](README.md#development) and the
  [workflow](docs/development-workflow.md) for checks. Run `make all`
  from the root. Run `make check-release` separately from a clean
  checkout for release and installation scripts.
- Keep one Go module, `github.com/bhilton/remote-agent`. Pin the exact Go
  patch release in `go.mod` for CI. Format with `gofmt` and document
  exported identifiers. Keep `go fix -newexpr=false -diff ./...` clean,
  including `GOOS=windows` and `GOOS=linux` for tagged changes. Leave
  `newexpr` off to preserve helpers like `client.Seconds`.
- Ship static Go binaries without cgo. Allow cgo only in development tools
  such as the race detector (ADRs 0011 and 0024). Use `golang.org/x/sys`
  or pure Go wrappers and load missing Windows calls with
  `windows.NewLazySystemDLL`.
- Never pass a local buffer address as a `uintptr` to an integer-buffer
  Windows API wrapper such as `QueryInformationJobObject`. Stack growth
  can move the buffer. Use a lazy procedure's `Call` to keep it in place
  as in `internal/runner/tree_windows.go`.
- Check current release history before adding dependencies. Choose mature,
  maintained, widely used libraries. List every module linked into agent
  or client in `acceptance/dependencies_test.go` in the same change
  (ADR 0024). Follow the [dependency guide](docs/dependencies.md) for Renovate.
- Limit `client` imports to the standard library and `internal/tlsfiles`,
  which uses only the standard library (ADR 0021).
- Keep `github.com/getkin/kin-openapi` in acceptance only. Read its changelog
  before upgrades and verify rejections with `acceptance/openapi_check_test.go`
  (ADR 0022).
- Never commit build outputs. Building a single command without `-o`
  can leave a binary in the repo root. Tracked binaries and files over 1 MiB
  need named exceptions in CI.

### Tests and examples

- Keep `acceptance/` black-box. Use `client` and documented files, never
  import `internal/`. Each case calls `covers` with requirement IDs or ADRs.
  Run tracked `acceptance/testprog` for portable commands. Exercise both
  modes for distinct transport behaviour lacking dual coverage (ADR 0022).
- Validate every response against OpenAPI, including direct connection
  cases. Reject unlisted fields and check follow frames line by line.
- Keep source-only checks in the [portable suite](acceptance/bundle/README.md)
  builder's explicit list and out of `acceptance_bundle` builds.
- Keep disruptive controller cases on the host behind `!acceptance_bundle`.
  Separate forced restart opt-in from rehearsal. Never retry an ambiguous
  disruption or agent launch. If the guest never returns, finalize the host
  verdict before separate restoration (ADRs 0047 and 0022).
- Tests in `runner`, `tracker` and `detach` run the test binary as real child
  processes. Wait for leftovers with `internal/testproc` so Windows can
  remove the binary.
- Use the root uv lock for all Python projects. Run integration uncached
  with the consumer and both examples using the same installed wheel.
  Go's cache misses Python changes and workspace imports can hide packaging
  failures (ADR 0054).
- Keep Go available for workload tests to build the real executor. Share
  event fixtures with the Python framework (ADR 0055). Use public client
  operations in the Python 3.14+ HTTPS controller except for the
  single-response inspection helper that preserves unknown fields (ADR 0054).
- Run Linux REL-4 only by opt-in on disposable hosts. Override only
  `ExecStart` in the shipped unit for root, adding only `User` and `Group`
  for ordinary service. Never supply delegation or restart policy. Clean
  up surviving commands even for inactive units (ADRs 0040 and 0048).
- Portable Linux tests without delegation must leave shipped unit and
  default-selection tests exercising real defaults (ADR 0051).

### Platforms, CI and releases

- Target Windows 10 x86-64 and Ubuntu 24.04 x86-64 and ARM64. Allow weaker
  macOS development fallbacks and avoid extrapolating Mac measurements
  to production (PLAT-2). Use build tags and compile for all targets.
- Test locally on macOS before pushing because CI only cross-builds and
  vets darwin/arm64. Keep builds and `go fix` checks for every target,
  plus vet and tests without cgo and with race detection on both Ubuntu
  architectures and windows-2022 and windows-latest.
- Ubuntu jobs must test delegation under both accounts and standalone
  operation as an ordinary account denied cgroup creation. Check for
  survivors before service teardown (ADR 0051).
- Windows jobs must run the [disposable mounted-volume probe](docs/experiments/2026-12-directory-traversal.md)
  then set the clock to verify stable boot identity.
- Align govulncheck targets with the CI cross-build matrix. Include new
  command entry points reached through reflection in the shipped scan
  (ADR 0024).
- Add required CI jobs directly to `check.needs` in
  `.github/workflows/ci.yml`. The gate sees only direct dependencies (ADR 0022).
- Preserve `(MINOR)` and `(MAJOR)` in squash subjects. Other main commits
  increment the patch ([release procedure](docs/release.md), ADR 0054).
