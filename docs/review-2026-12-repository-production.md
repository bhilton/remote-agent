# REPO-1c — Production code and dependencies

Keep the production files and dependency declarations reviewed at
[a07c84c](https://github.com/bhilton/remote-agent/commit/a07c84ca59375a1d4a73ab629860d897d4d03f86).
For PLAT-1, PLAT-2 and QA-1, the review traced consumers from build
inputs through the
[release candidate](https://github.com/bhilton/remote-agent/actions/runs/53078371289).
It found no unused module or production file to remove. It did not
assess the suitability of newer dependency versions.

## What runs on the target?

The [entry point](../cmd/remote-agent/) and [CLI](../internal/cli/cli.go)
dispatch three roles in one executable. Kong discovers commands through
struct tags. Include the agent and runner entry points in
[dependency scans](dependencies.md#checking-go-vulnerabilities) because
call graphs can miss reflective dispatch.

| Task | Consumers and boundaries |
| --- | --- |
| Serve and inspect | `agent` uses `config`, `agentlog`, `boot` and `buildinfo` for settings, logs and target identity. `server` serves the [HTTP contract](../api/openapi.yaml). The agent and Go client use `tlsfiles` to load credentials. |
| Admit and recover commands | `tracker` indexes `process` records, reconciles runner locks and launches through `detach`. The separate `runner` survives agent replacement and records the exit it observes. `state` and `fileio` support locking and retained records. |
| Prove Linux containment | The hidden `containment-probe` runs during the [Linux placement check](../internal/runner/containment_linux.go). `cgroup` also supports [cleanup after runner loss](adr/0052-linux-cgroup-recovery.md). A successful probe alone cannot establish cleanup of earlier work. |
| Transfer files and follow logs | `files` supplies access, identity and replacement semantics. `follow` uses identity and delivered bytes to detect rotation and rewrites. Preserve the [documented limits](adr/0033-following-files.md). |
| Launch the Linux service | The [unit](../deploy/systemd/remote-agent.service) delegates cgroups and allows runners to survive agent restarts. [Storage verification](../deploy/systemd/verify-storage) is a separate condition for installations with a persistent mount. Neither file is embedded in the Go executable. |

The [simplicity review](review-2026-12-simplicity.md#3-what-was-examined-and-found-justified)
records why the supervision, storage and follow mechanisms stay.
Check indirect callers before classifying symbols as unused. For example,
[outputFrames.ReadFrom](../internal/server/output.go) implements
`io.ReaderFrom`. Tests use [Follower.Pass](../internal/follow/follower.go)
to exercise one iteration of the same logic used by continuous following.

## Which files enter each build?

With Go 1.27.5 and `CGO_ENABLED=0`, the agent and Go client builds
selected 128 of 129 tracked production Go files. This count covers
`cmd`, `internal` and `client`, excluding `*_test.go` and the
[test helper](../internal/testproc/). It counts each path once across
all builds. The shared credential reader appears in both columns below.

| Target | Agent files | Client files |
| --- | ---: | ---: |
| Linux amd64 | 99 | 9 |
| Linux arm64 | 99 | 9 |
| Windows amd64 | 86 | 9 |
| macOS arm64, development only | 89 | 9 |

The exception, [tree_otherunix.go](../internal/runner/tree_otherunix.go),
supplies `groupMembers` for other Unix builds. The shared Unix caller
counts a live group as one when enumeration is unavailable. A FreeBSD
amd64 cross-build of the runner package selected this fallback and
compiled. This establishes a caller outside the matrix without extending
[platform support](adr/0011-implementation-language-go.md).

## Which dependencies reach consumers?

- **Agent.** All three candidate binaries recorded the reviewed revision
  and `CGO_ENABLED=0`. They link Kong v1.17.0 for command parsing
  and `x/sys` v0.51.0 for OS interfaces. These match the [allowlist](../acceptance/dependencies_test.go).
- **[Go client](../client/).** Eight client files and the shared
  [credential reader](../internal/tlsfiles/) use only the standard
  library beyond that local boundary. [Import checks](../client/imports_test.go)
  also inspect test sources.
- **[Python client](../python/src/remote_agent/).** The wheel matched all
  15 modules and `py.typed` byte for byte. Its [runtime requirements](../python/pyproject.toml)
  are `cryptography>=51.0.1` for X.509 checks and `urllib3>=2.8.0` for
  pooled HTTPS and streaming. The locked CPython 3.14 installation
  resolved 51.0.1 and 2.8.1 respectively, with cffi and pycparser through
  cryptography. The wheel leaves resolution within those ranges to the
  consumer. All 47 public exports resolved in an isolated installation.
- **[Acceptance and examples](review-2026-12-repository-tests.md).**
  kin-openapi checks responses against OpenAPI. Its graph accounts for
  the four indirect requirements in [go.mod](../go.mod) via JSON Pointer,
  routing, JSON Schema and text handling. YAML v4 also enters that graph
  and is a direct import of the [sample manifest reader](../examples/workload/reference/fetch.go).
  These libraries stay outside both shipped Go graphs.

## Repeating the checks

From the repository root, list selected packages, their modules and
source files for each target. Change the OS and architecture together.

```sh
for pkg in ./cmd/remote-agent ./client; do
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go list -deps -f \
    '{{if not .Standard}}{{.ImportPath}} {{with .Module}}{{.Path}}{{end}} {{join .GoFiles " "}}{{end}}' "$pkg"
done
```

Compare the results with `go version -m` on each downloaded agent. A single
`go mod why -m` path can point to a test or example even for a module
used by the agent.

Use the [dependency checks](dependencies.md#what-to-review) and
[release verification](release.md#verify-publication) together. The
review also ran `go mod verify`, `go mod tidy -diff`, `uv lock --check`,
the Go import and dependency checks, the storage guard test and
uncached installed-wheel integration. The [operation coverage check](../acceptance/python_client_test.go)
accounts for all 18 API operations. Matching-version tests leave
[upgrade and rollback qualification](state-compatibility.md) open.
