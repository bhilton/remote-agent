# 0057. Supervise a prepared workload and its subprocesses

- **Status:** accepted (Q101.1–Q101.3)
- **Date:** 2026-12-31

## Context

A framework can deploy one Go executable and invoke it twice. Preparation
fetches dependencies. Execution launches a plugin that may run several
tools concurrently. Timing out one tool should leave its siblings
undisturbed. A lost executor must still leave an outer owner able to
end the attempt (PROC-2, PROC-5, PROC-6, PROC-11, QA-1).

In the [nested trials](../experiments/2026-12-nested-timeouts.md), a Linux
tool and its child survived the loss of their supervisor. A Windows
console broadcast reached a sibling in a different job. Exit status and
sibling liveness alone missed these failures. The [existing example](0055-workload-example.md)
teaches deterministic artifact verification with a fixed event sequence.
Concurrent tools need different evidence.

## Decision

Build a companion under `examples/workload/reference/` with a Go
`workload` command, a small Python SDK, one plugin and a framework driver.
Keep the current example runnable unchanged. Keep workload descriptions,
runtime installation, operation results and verdicts out of the agent
and the published client. Use the same executable and workspace layout
locally and through the agent.

- Give prepare a workload manifest URL and an independently supplied
  SHA-256 digest. Use the verified manifest to fetch pinned inputs,
  including uv and Python for the target. Only prepare requires access
  to the source. Adding a workload needs no Go rebuild.
- The framework owns an exclusive attempt directory and a finite budget.
  Submit prepare and run as separate commands. Require evidence of
  successful preparation and cleanup before run. Reject either phase
  on any [observed stop](0055-workload-example.md#stops-during-cleanup-q103),
  even if the command exited zero. Only files cross the handoff.
- Bind both commands to one inspected instance. Reconcile an ambiguous
  start by request ID without replay. If the original submission is
  unresolved, withdraw the assignment. On Linux require confirmed
  cgroup cleanup. On Windows require successful executor drain and
  phase evidence because the agent omits cleanup.
- Each command owns a boundary around its children and stays outside
  that boundary. Prepare owns installers. Run owns the plugin including
  every exec supervisor. Each exec owns one tool tree. Establish
  containment at creation and refuse unsupported placement.
- Use delegated cgroup v2 on Linux and nested jobs with private
  kill-on-close handles on Windows. Start with targeted forced stop for
  individual Windows tool timeouts because console broadcasts can cross
  job boundaries. Keep the agent's outer stop policy unchanged.
- Trust the plugin to follow the SDK. Allow continuation after a known
  operation result only with verified drain. On exec loss or missing
  proof, fail the attempt and drain the entire plugin tree. Leave
  independent enforcement against a plugin that ignores the SDK out
  of scope.

## Alternatives considered

- Repeating a submission can admit work after the controller has given
  up waiting. History lookup avoids issuing another command. A missing
  record cannot exclude an in-flight request.
- Embedding uv in the Go executable removes a bootstrap download. It
  also ties the installer version to each platform build. This is
  independent of where the manifest lives. The sample already needs
  connectivity for the project and can exercise the same verified
  download path for uv. Revisit embedding for restricted deployments.
- Embedding the workload description couples workload updates to Go
  builds. Preinstalling uv and Python would leave the bare-target
  handoff untested.
- Running each tool through the agent would require a separate path for
  standalone use and put controller authority inside the plugin.
- Selective recovery after exec loss would require the parent to own
  each operation before launch and coordinate admission during recovery.
  The experiment used a cooperative plugin and an external gate. Whole
  attempt failure needs neither a registration protocol nor a new service.
- Reusing the original event stream for concurrent operations would
  invalidate its fixed ordering and existing consumers.

## Consequences

The [acceptance plan](../workload-reference.md) separates preparation,
operation isolation and integration. The example needs an outer owner
even locally. In particular, a Linux cgroup does not terminate its
members when its creator dies. Hosts without suitable delegation cannot
demonstrate this guarantee. A disposable environment can be withdrawn
as a whole when cleanup is uncertain. Only the framework or scheduler
can decide when the hardware is safe to reuse.
