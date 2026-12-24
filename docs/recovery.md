# Recover a machine with independent agent state

Use separate state directories when a machine can boot into a rescue OS.
A damaged normal request index then blocks new normal commands while a
healthy recovery agent can still collect evidence and run repair work.
A failure of the shared volume can affect both environments.

For a disposable test of startup, handoff and repair, see the
[Ubuntu recovery qualification](recovery-qualification.md).

## Provision the two environments

```text
Persistent volume
├── Agent installation and credentials
├── Configuration
│   ├── Normal     (boot_mode = normal)
│   └── Recovery   (boot_mode = recovery)
└── State
    ├── Normal     (agent logs, process records and captured output)
    └── Recovery   (agent logs, process records and captured output)
```

Set [`state_dir`](configuration.md) explicitly in each configuration.
Use separate, private directories outside the partition being reimaged.
Check the backing directories even when the two systems use different
mount paths. Each needs its own lock, request history and cleanup records.
Never copy one history into the other or select an empty directory to
clear an admission failure.

Verify the intended volume is mounted before starting the service.
On Ubuntu use the [persistent storage profile](configuration.md#ubuntu-with-persistent-state)
to check mount identity and writability before each service start. A missing mount
can leave an ordinary directory at the same path with an empty history.
Record where the rescue OS can read normal logs and captured output.
Keep the controller's job records and collected evidence off the machine.

## Decide what can run

```mermaid
flowchart TD
    A[Normal job fails or contact is lost] --> B[Pause submissions and preserve job records]
    B --> C{Exclusive handoff confirmed?}
    C -->|No| D[Keep machine out of the pool]
    C -->|Yes| E{Assigned recovery agent verified?}
    E -->|No| D
    E -->|Yes| F[Collect accessible evidence]
    F --> G{Ready and repair authorized?}
    G -->|No| D
    G -->|Yes| H[Submit a fresh recovery command]
    H --> I[Verify normal environment before reuse]
```

1. Mark the machine dirty. Retain the assignment, original request body,
   request ID, expected instance ID and any known process ID. Preserve
   available diagnostics before rebooting if possible.
2. Confirm the previous OS has stopped or independently establish that
   the old agent and its work are gone. Runners can survive an agent
   restart. A new instance ID and recovery's cleanup checks cannot
   establish exclusive use of the machine.
3. Verify scheduler assignment, mutual TLS, the persistent mount and
   the pinned version. Inspect `GET /v1/agent` for `boot_mode: recovery`
   and a nonempty `instance_id`. An address or shared credential alone
   cannot establish assignment. Stop if the environment is uncertain.
4. Collect evidence before destructive work. Keep a record of missing or
   unreadable files. If evidence needed to authorize repair is unavailable,
   quarantine the machine for review.
5. Require a complete recovery request index, the intended containment
   mechanism, available containment and cleanup readiness. Follow the
   [admission checks](configuration.md#command-containment) even for privileged rescue work.
   An incomplete recovery index permits diagnostics but refuses new
   commands with 503 `request_index_incomplete`.
6. Authorize each repair separately. Use a fresh request ID and bind
   `expected_instance_id` to the inspected recovery instance. Never
   rebind an uncertain submission. After the machine returns, verify
   the normal environment, assignment, version and readiness again.
   Reimaging the OS may leave a damaged persistent normal index intact.

## Collect evidence and reconcile the job

Use the authenticated file API with paths as seen by the rescue OS.
Collect normal `agent/log/` files, application logs and, for a known
process ID, any captured `processes/<id>/stdout.log` and `stderr.log`.
A stream may have been merged, discarded or removed. Preserve private
process records as opaque files if needed. Only the original environment's
process API should interpret them.

| Observation | Controller action |
| --- | --- |
| Original process ID known | Read it from the original agent and check it against the job record. |
| Only the request ID is known | Search all relevant [process pages](adr/0027-start-requests.md) on the original agent for a unique match. Listing cannot verify the submitted body. |
| Verified terminal outcome | Record the reported outcome. Check external effects separately, especially after interruption. |
| Original process still running | Continue tracking it and defer handoff. |
| Missing, ambiguous or unreadable record | Keep the outcome unknown. Follow [incomplete request recovery](configuration.md#incomplete-request-recovery) if repair is possible. |
| Recovery has no match or refuses a stale submission | Keep the original outcome unknown. Recovery sees only its own history. |

Output can show progress without proving completion. An absence of output
cannot rule out execution. A job can be marked failed and a separate
repair authorized while the original command remains unresolved. Preserve
that uncertainty and account for effects outside the reimaged partition
before reuse. Never infer permission to resubmit from a lookup miss.
