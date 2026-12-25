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
- State compatibility begins with the first deployment where process
  records or a controller's cursor must survive replacement of the agent.
  Apply the [deployment checklist](../state-compatibility.md) before that
  deployment and each later one.

### State across releases (Q67.5c)

Keep the formats provisional while all state is disposable. We can
exercise compatibility before deployment without making an experimental
build a permanent dependency. Once a controller relies on retained state,
even a rollback can encounter data written by another release.

Freeze process directory layout and publication semantics, stored requests
and fingerprints, record and event meanings, runner attribution, stop
requests, outcomes, captured output and byte offsets, and follow cursor
semantics and encoding (ADRs 0009, 0027, 0028, 0031 and 0033). Preserve
existing behavior when adding fields or events. An older reader must be
able to ignore additions safely. Cursor additions must also be safe to lose
when the older agent reissues a cursor.

Temporary staging contents, in-memory representations and the exact
compressed bytes of a cursor can vary. Operational logs have their own
contract (ADR 0020). The API release boundary remains separate.

Retain immutable process and [cursor fixtures](../../internal/follow/testdata/compatibility/README.md)
from each deployed revision with producer details and expected results.
Ordinary tests discover every generation. Reviewers verify completeness
against the deployment history because a reader cannot detect a deleted
generation from the remaining files alone.

### Process compatibility (Q67.5a)

Use process format 2 as the development baseline. Preserve directory and
publication rules, field types and meanings, defaults, stop requests,
final outcomes and the precedence of runner outcomes over agent verdicts.
New fields and events must be safe for an older reader to ignore. For
example, an extra event cannot replace `finished`. An older reader could
otherwise report an interrupted command after it had already finished.

Keep the stored fingerprint stable for every previously accepted request.
Normalization, omitted defaults, JSON field order and encoding affect
that fingerprint (ADR 0027). An older agent can reject unsupported request
options. It must still reserve retained IDs and preserve outcomes. Never
drop an unsupported option to make a retry executable.

Keep [process fixtures](../../acceptance/testdata/processes/README.md)
from an identified producer, with original requests and expected results.
Ordinary tests read private copies. Generating records in those tests would
let a reader and writer change together undetected. A reviewed change may
replace the development baseline before the first deployment. Keep deployed
fixtures immutable. Reading them checks only one direction. Verify both
directions with the actual controller pins before rollout (ADR 0013).

### Supported Python client (Q35)

Ship a small, installable Python client alongside the Go client. A planned
production controller already has an interface for remote execution. Its
backend needs reliable access to the HTTP contract while the controller
continues to own scheduling, target assignment and evidence collection.

M6 exercised two independent implementations. Both must consume binary
payloads across HTTP chunk boundaries, preserve offsets, distinguish
complete cursor groups from interrupted ones and handle certificate and
HTTP errors. An OpenAPI schema alone cannot teach a stream decoder where
to resume. Maintain these protocol responsibilities with the agent so
changes to the wire format and the clients can be tested together.

Provide typed operations, mutual TLS support, structured errors and
streaming primitives for files, output and logs. Expose offsets and
cursors. Callers control timeouts, connection reuse and retry policy.
Do not silently repeat operations that can cause side effects.
The application owns outage budgets, verification policy, evidence
layout, orchestration and integration with other backends.

[ADR 0054](0054-python-client.md) defines packaging, supported versions,
compatibility, distribution and the execution model. Move each workflow
to the installed package as its operations become available and keep
exercising it against real agents. The example's modules have no public
import contract.

### Application readiness (Q93)

The test framework decides when an application is ready. It selects the
signal, matches application messages, sets the startup deadline and decides
how to handle early exit. The client exposes process state, waits, output
offsets and file cursors. A running process can still be initializing.

## Alternatives considered
- **Generic readiness checks in the agent or client.** A log message can
  mean different things across applications or come from a previous run.
  The framework knows which instance and which signal the test requires.
- **Document the protocol and maintain only the example for Python.**
  A production backend would have to copy the stream handling, maintain
  another implementation or depend on private example interfaces.
- **Publish the controller as a full SDK.** Its command-line exit codes,
  local sidecars and log journal serve one application. Supporting them
  as library policy would duplicate responsibilities in the consumer.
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
- The Python package needs its own release and compatibility tests.
  The example exercises only part of the API, so its integration tests
  alone cannot establish coverage of the package.
