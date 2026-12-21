# 0024. Robust third-party libraries are welcome; shipped binaries stay free of cgo

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The agent is built without cgo, as static binaries that one toolchain
cross-compiles for every target (ADR 0011). Earlier records also lean on
keeping third-party dependencies few: ADR 0019 counts a parser dependency
against TOML and YAML, and ADR 0020 writes log rotation by hand for the same
reason. No record says what the rule for dependencies is.

The first milestone needed two libraries: one to check responses against the
OpenAPI document (ADR 0022) and one to parse the command line. The agent runs
with full privileges on the system under test, so every library linked into
it is code that runs there. Some development tools, such as Go's race
detector, need cgo on Linux and Windows.

## Decision
**Third-party libraries.** A library may be used when it is robust: mature,
maintained and widely used. A library that is new or no longer maintained is
not used. Its current release history is checked at the time it is chosen,
not recalled.

- Every module that is linked into the agent or into `client` is listed in
  `acceptance/dependencies_test.go`. A test fails when a shipped package
  links a module that is not listed, so a new dependency is always a visible
  change.
- `client` and its shared credential reader use no external modules. ADR 0021
  limits the client's imports to the standard library and `internal/tlsfiles`.
- A library that only the acceptance suite uses is not linked into the agent
  (ADR 0022). The same test enforces that.
- A library that is still at version 0 is pinned, and its changelog is read
  before the version is raised.

**Updates.** Run Renovate in a scheduled GitHub Actions job for this
repository. A fine-grained token in a branch-restricted environment
lets update PRs run CI without a separate GitHub App installation.
The job also runs on manual dispatch from the default branch. Keep
shipped dependencies individually reviewable. Group routine indirect Go
updates so their versions can advance without waiting for a direct
dependency to raise its minimum. Pin workflow actions by commit with
a release comment so that CI runs reviewed code and the version stays
visible. The [maintainer guide](../dependencies.md) describes the checks.

**Go vulnerabilities (PLAT-1, PLAT-2).** Run govulncheck in source mode
on the agent and public client for every target without cgo on pull requests
and pushes to main. A reachable finding fails the check. Run it again
daily because advisories can appear without a code change. Daily and
manual runs also scan all packages including tests, so a test-only
finding gets attention without blocking an unrelated pull request.
Treat an incomplete scan as a failure. Use the project's exact Go release
and a separately pinned scanner with the live Go vulnerability database.
Renovate maintains the scanner pin outside the project's module graph.

Include the agent and runner packages as entry points because command
dispatch uses reflection. In a synthetic check, scanning just the command
and client missed a Windows boot query. Also scan the compiled acceptance
test on daily and manual runs. With govulncheck v1.11.0, even a source
scan with `-test` omitted kin-openapi, which only test files import.
The binary scan found the synthetic advisory for `openapi3.NewLoader`.

**Command line.** The command line is parsed with `github.com/alecthomas/kong`.
No option is bound to an environment variable, because settings never come
from the environment (ADR 0019).

**Operating system interfaces.** They are reached through `golang.org/x/sys`
or another wrapper written in Go, not through cgo.

**cgo.** Everything that ships is built with cgo turned off; ADR 0011 is
unchanged. cgo may be used by development tooling that never ships. The race
detector is the first case: CI runs the tests once without cgo, as the agent
ships, and once more with the race detector.

**Earlier records.** The decisions of ADR 0019 and ADR 0020 stand. Where their
reasoning says that the project avoids dependencies, this record is the
current rule.

## Alternatives considered
- **Block on every affected module version.** A module may contain
  packages or functions we never use. Source analysis gives reviewers
  call paths to investigate, though it can miss calls through reflection.
- **Hosted Renovate app.** It manages its own credentials, but installing
  an external app may require approval after a repository transfer.
- **Built-in workflow token.** Updating workflow files needs workflow
  write access. CI for PRs opened with the built-in token can also
  require manual approval.
- **Standard library only, with each exception argued separately.** It keeps
  the dependency list short, but it makes the project write and maintain code
  that a well-kept library already provides, such as checking a response
  against an OpenAPI document.
- **No rule.** A library that is new or abandoned would then run with full
  privileges on every system under test.
- **The standard library's `flag` package for the command line.** Enough for
  one command with two options. The command-line client planned for M10 has
  many commands, and their parsing, help and validation would be written by
  hand.
- **Allowing cgo in shipped binaries where it is convenient.** Cross-building
  every target from one machine would need a C toolchain for each of them,
  and the binaries would no longer be static.

## Consequences
- The token owner must rotate the credential and replace it after a
  transfer. The destination must permit the action, image and token.
  The update policy stays in the repository.
- `go.mod` lists dependencies, and reviewing one happens where it is added to
  the list in the acceptance suite.
- An upgrade of a version 0 library can change behavior. For the OpenAPI
  check, `acceptance/openapi_check_test.go` holds one wrong response for each
  rule and shows whether the check still refuses it.
- The binaries remain static and are still cross-built from any development
  machine.
- The CI step that runs the race detector needs a C compiler on the machine,
  and it tests a build that differs from the shipped one in that respect.
  The step without cgo remains the reference.
- Without cgo, Go resolves host names itself on Linux. It reads
  `/etc/resolv.conf` and `/etc/hosts` and ignores resolver plug-ins of the
  operating system. This only matters for the host name in the URL of the
  startup notification (CONN-2).
