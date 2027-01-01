# 0058. Callers coordinate conflicting state writes

- **Status:** accepted
- **Date:** 2027-01-01

## Context

The [caller audit](../review-2027-01-rename-contract.md) found that
the agent already coordinates publication by record. For example, the
first stop must stand across concurrent requests (PROC-5, CONN-4).
Locking only the rename would still allow two writers to decide to
publish different stop times. Recovery must also check for an outcome
under the runner lock before settling an unowned process (PROC-2).

## Decision

Callers own conflicting updates, including any check that determines
whether to write. Each write stages its own complete file in the
destination directory. Durable writes flush before closing and require
an existing parent so late writes cannot recreate withdrawn records
(REL-1, OPS-6). Publish by rename, report errors and attempt temporary
cleanup on failure. Keep the bounded Windows retry policy. Independent
staging does not guarantee that competing replacements will all succeed.

## Alternatives considered

A mutex per destination avoided denials in the
[matched trial](../experiments/2027-01-matched-rename.md), but added
queueing, missed writers outside the process and assumed a known
destination identity. A global mutex could stall an unrelated stop.
Extending the retry window would delay persistent failures.

## Consequences

Test staging collisions separately from publication. Keep the
concurrent stop, recovery and withdrawal checks. Exercise competing
renames as a diagnostic. The [upload contract](0032-file-access.md)
and responsibility for controlling the destination stay with FILE-1
callers. This decision adds no synchronization to the file API.
