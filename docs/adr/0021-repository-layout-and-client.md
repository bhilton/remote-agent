# 0021. One Go module with a public client package

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The project builds one binary with several roles and a separate Windows
launcher (ADR 0006, ADR 0009). The acceptance suite is black-box and needs a
client for the API from the first milestone (ADR 0015). Remote systems will
need a client as well (Q35). The module path appears in every import, so it
has to be chosen before the first code.

## Decision
The module path is `github.com/bhilton/remote-agent`. Everything is in that
one module.

```
cmd/remote-agent/            agent, runner and self-check roles
cmd/remote-agent-launcher/   Windows launcher, added in M7
client/                      public Go client for /v1
internal/                    everything else, one package per concern
acceptance/                  the acceptance suite
examples/controller/         standalone Python controller (ADR 0045)
api/openapi.yaml             the API description (ADR 0012)
docs/
```

- `client` is public from the first milestone and grows with the API. It
  imports only the standard library and this module's `internal/tlsfiles`.
  That package imports only the standard library. Both peers must reject
  the same malformed credentials. Sharing the parser prevents their rules
  from drifting without adding an external dependency. The import test
  checks both packages, including test files.
- The acceptance suite calls the agent through `client`. It never imports
  `internal/`, and a test in the suite enforces that.
- The command-line tool is built on `client` at M10.
- Neither `client` nor `/v1` carries a compatibility promise before the first
  release. The rule that `/v1` only grows (ADR 0012) binds from then on.
- The same holds for what one version of the agent leaves for the next: the
  records in the state location, the stored form of a start request, and
  the follow cursor. Until an agent is put on a machine whose state has to
  outlive that version, no other version can meet them, and they may change
  freely. From that first deployed version on they change only by adding
  fields (ADR 0009, ADR 0033), and fixtures written by each such version
  are kept as tests.

## Alternatives considered
- **The suite in a module of its own.** The compiler would then forbid imports
  of `internal/`, and the suite's dependencies would stay out of the main
  module. Two modules need a workspace file and matched versions, and an
  import check gives the same guarantee.
- **Keep the client internal until the API settles.** It would have to be
  moved and reviewed again before release. The suite is its first real user
  either way.
- **The client in a separate repository.** The API and the client change
  together in every milestone.

## Consequences
- Every acceptance case exercises the client from the start.
- A mistake made the same way in the client and in the agent, such as a
  misspelled field name, would pass the suite. The check of every response
  against the OpenAPI document is the independent reference
  ([ADR 0022](0022-acceptance-harness.md)).
- Packages that only the suite needs appear in `go.mod` but are not linked
  into the agent.
- The module path names the hosting account. Moving the repository means
  changing the import paths.
- Whether to ship a Python SDK stays open (Q35).
