# 0021. One Go module with a public client package

- **Status:** accepted
- **Date:** 2026-12-07

## Context

The black-box acceptance suite needs a client that uses the same public
interface as a remote controller (ADR 0015). Keeping the clients and agent
together lets us test protocol changes in one revision. The suite must
still detect mistakes shared by the agent and a client.

## Decision

Use one Go module, `github.com/bhilton/remote-agent`. The agent starts
its runner from the same binary ([ADR 0009](0009-per-process-runner.md)).
The optional Windows launcher (M7), self-check role (M8) and command-line
client built on the Go client (M10) are [planned](../plan.md#milestone-overview).

- The public [Go client](../../client/) imports only the standard library
  and `internal/tlsfiles`. That package uses only the standard library.
  Sharing the credential parser keeps both peers consistent without
  adding a dependency for callers. The [import test](../../client/imports_test.go)
  checks both packages, including their tests.
- The [acceptance suite](0022-acceptance-harness.md) exercises the Go
  client and makes direct requests where it needs control over the wire.
  An [import check](../../acceptance/imports_test.go) keeps agent internals
  out of the suite.
- From the first release, changes to `/v1` must be additive (ADR 0012).
  State compatibility begins with the first deployment where process
  records or a controller's cursor must survive agent replacement. Apply
  the [deployment checklist](../state-compatibility.md) before that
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

Ship a [typed Python wheel](../../python/README.md) with the agent.
Both clients must handle binary data across HTTP chunk boundaries,
preserve offsets, distinguish complete cursor groups from interrupted
ones and handle certificate and HTTP errors. An OpenAPI schema alone
cannot teach a stream decoder where to resume.

The client handles mutual TLS, structured errors and streaming for
files, output and logs. It exposes offsets and cursors without silently
repeating operations that can cause side effects. The framework owns
scheduling, assignment, timeouts, connection reuse, retry policy and
evidence collection.

The [controller](0045-first-controller.md) and the remote path of the
[workload example](0055-workload-example.md) exercise the installed
wheel against real agents. Only the [client](0054-python-client.md)
has a supported Python interface. The framework can integrate it
without adopting either example's orchestration policy.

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
- **The suite in a module of its own.** A separate module could isolate
  test dependencies, but would require coordinating versions. The
  import check enforces the black-box boundary in a single module.
- **Keep the client internal until the API settles.** It would have to be
  moved and reviewed again before release. The suite is its first real user
  either way.
- **The client in a separate repository.** The API and the client change
  together in every milestone.

## Consequences
- The Go client and agent could agree on a misspelled field. Checking
  the Go harness's exchanges against [OpenAPI](../../api/openapi.yaml)
  provides an independent reference (ADR 0022).
- Packages that only the suite needs appear in `go.mod` but are not linked
  into the agent.
- The module path names the hosting account. Changing that path
  requires updating imports.
- The Python package needs its own release and compatibility tests.
  The example exercises only part of the API, so its integration tests
  alone cannot establish coverage of the package.
