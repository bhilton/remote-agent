# 0053. Identify one serving lifetime

- **Status:** accepted
- **Date:** 2026-12-23

## Context

The [Q79.1 experiment](../experiments/2026-12-target-continuity.md)
showed that a command could first execute in recovery after a controller
inspected a normal agent. With independent state, an accepted command
could run twice. An address, credentials and even the boot identity can
stay the same when a different agent answers. A controller needs to
identify the particular agent it inspected (OPS-8, PROC-2, REL-4, PLAT-4).

## Decision

Generate a fresh opaque random `instance_id` once at serving startup.
Keep it in memory for that lifetime. Report it as a required nonempty
string on `GET /v1/agent` in developer mode and over mutual TLS. Clients
compare it for exact equality. A new connection, credential replacement
or readiness change leaves it unchanged. Restarting the agent generates
another value even with the same boot, state, configuration and binary.

The value is public to callers and conveys no authority. Provisioning
and orchestration still establish target assignment ([ADR 0008](0008-mutual-tls.md)).
The controller must verify that the reported environment is the intended
one before adopting the ID. A controller that needs this guarantee
cannot use an absent or empty identity from an older agent.

### Command admission (Q99.2a)

Require `expected_instance_id` in the JSON body for new command execution,
including anonymous starts and developer mode. Unknown body fields are
rejected by older agents. Never drop this field to work around a refusal.
Keep the original value in the request fingerprint and across retries.
Preserve historical fingerprints when the field is absent.

Generate the ID once and supply the same value to inspection and the
tracker. The tracker checks admission under its existing lock. Checking
in the HTTP handler would prevent recovery after a restart. The stored
fingerprint already binds the request to its instance, so there is no
separate identity record.

Validate the request as usual first. A request valid on one OS can be
invalid on another, for example because of its working directory.
Reject explicit null, empty and non-string identities as invalid requests.
Omission preserves historical replay. A new command with no identity
receives 400 `invalid_request` after the index check. The Go client always
sends the field, even when empty, so an older agent cannot silently
execute an unguarded request.

Resolve unambiguous retained repeats and conflicts before applying
launch checks ([ADR 0027](0027-start-requests.md)). Keep incomplete
request recovery ahead of the instance check. For new work, reject
a mismatch with 409 `agent_instance_changed` before containment and
cleanup checks, without recording or launching anything. An earlier
attempt may still have run. Never refresh an uncertain submission's ID
automatically. After a planned transition, inspect the new environment
before authorizing new work.

### Independent recovery state (Q99.4a)

Provision distinct, persistent `state_dir` paths for normal and recovery
mode. Each agent owns only its configured history and applies all admission
checks there. An incomplete normal index must leave healthy recovery
available. An incomplete recovery index blocks new rescue commands.
The orchestrator verifies the mount and exclusive handoff first. A new
instance or a free agent lock cannot establish that old runners are gone.

Use the [recovery procedure](../recovery.md) to collect accessible logs
and output through the file API. Consult the original environment's
process API for authoritative outcomes. An absent record, an unavailable
index or a refusal by a replacement cannot rule out an earlier execution.
Keep unresolved work uncertain. Authorize recovery commands separately
with fresh request IDs bound to the inspected recovery instance.

## Alternatives considered

- Inspecting before each submission leaves a race before acceptance.
- Boot mode alone allows a reboot into the same mode. The boot ID can
  be unavailable and survives an agent restart that selects new state
  ([ADR 0023](0023-boot-identity-and-boot-mode.md)).
- A persistent generation adds a record to publish, validate and repair.
  A fresh serving ID avoids depending on the state it helps protect.
- A PID can recur and the wall clock can move backwards. Neither a PID
  nor a startup timestamp reliably distinguishes two serving lifetimes.
- Sharing state or a second execution ledger couples recovery availability
  to the integrity of records from the failed environment. A foreign
  process reader would also have to interpret incomplete records from
  another release. File access suffices for evidence collection.

## Consequences

A transition requires a new authorization decision when a replacement
cannot find an accepted request. A retained request can
still recover its outcome. Losing a record within the same serving
lifetime remains subject to the retention limits of ADR 0027.

Separate directories isolate index failures. They share the fate of the
underlying volume. Each lock and cleanup check covers only local state.
A real boot and reimage with the provisioned mounts remain to be qualified.
