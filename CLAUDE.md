# remote-agent — guidance for AI coding agents

## What this is
An agent that runs on a system under test (SUT). It takes work from a remote
controller, runs it on the target machine, watches its health, and reports
status, logs and results back.

**Status:** design phase. There is no implementation code yet. The design is in
`docs/design.md`, and decisions are recorded in `docs/adr/`.

## Hard rules
- **Keep the project vendor-neutral.** Do not put employer names, internal
  product or system names, codenames, internal hostnames, URLs or ticket
  references in code, docs, comments, test data or commit messages. Write any
  requirement that comes from a specific environment in generic terms
  (for example "the controller" or "a test farm").
- No secrets, credentials or real machine names in the repo.

## How we work
- One session per topic. Each session ends with its result written into the repo.
- When a design question is settled, add an ADR (`docs/adr/NNNN-title.md`, from
  `docs/adr/0000-template.md`) and update `docs/design.md` to match.
- Track open questions in the "Open questions" section of `docs/design.md`
  until they are resolved.
- Keep this file up to date as the stack, build commands and conventions are
  decided.

## Where things are
- `docs/design.md`: requirements, settled architecture points, open questions.
- `docs/adr/`: one record per decision. A "proposed" record is not yet agreed.
- `docs/architecture.md` and `docs/api.md`: drafts under review. Do not treat
  them as decided until the matching ADR is accepted.
- `docs/plan.md`: milestones, in build order.

## Stack, build and test
- Go, built without cgo as static binaries (ADR 0011). Standard library first;
  add a dependency only with a stated reason.
- Targets: Windows 10 on x86-64, Ubuntu 24.04 on x86-64 and ARM64. macOS is
  desirable.
- Module path `github.com/bhilton/remote-agent`, one module. The layout is in
  ADR 0021. The acceptance suite uses the public `client` package and never
  imports `internal/`.
- Test command, once the first code exists: `go test ./...`. The acceptance
  suite alone is `go test ./acceptance/...` (ADR 0022).
- Settings come from one JSON file (ADR 0019). The agent's log is JSON lines
  from `log/slog` (ADR 0020).
