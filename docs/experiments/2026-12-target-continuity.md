# Target and execution environment continuity (Q79.1)

This experiment predates [serving-instance binding](../adr/0053-serving-instance-identity.md).
A command intended for the normal OS first ran in recovery even with
the same address, certificate, key and state directory. The first
submission never reached the normal agent. The retry reached a real
agent configured for recovery with no record of the request, so it
accepted the command.

A retained request could prevent a second execution in the same state
directory. It could not constrain where the first execution happened.
This matters on machines that can automatically boot into recovery
while the controller is disconnected.

## What ran

On 2026-12-23 UTC the experiment used revision
`edf7cae2dd14af4a3acdfd1be5f8c689ed6aab7b` on macOS 27.3 ARM64,
Go 1.27.5, Python 3.14.10 and urllib3 2.8.1. The acceptance harness
built the agent and helper without cgo. All connections used mutual TLS
on loopback with disposable credentials. The agent and client CAs
were separate. The HTTPS origin stayed fixed within each case.

A helper appended one line per execution to a file outside both state
directories. The harness checked the process list, request ID, process
ID, exit status and marker count. In cases with separate state, each
agent could see only its own process. Counting the second agent's
records alone would miss a duplicate.

## Lost submission reply

The probe called the Python example's [submission loop](https://github.com/bhilton/remote-agent/blob/edf7cae2dd14af4a3acdfd1be5f8c689ed6aab7b/examples/controller/processes.py)
with its [TLS configuration](https://github.com/bhilton/remote-agent/blob/edf7cae2dd14af4a3acdfd1be5f8c689ed6aab7b/examples/controller/controller.py).
A wrapper intercepted the first waiting POST. After reading a completed
201 response, it withheld the reply from the loop and paused for the
transition. It then raised `ConnectionResetError`. The loop submitted
the identical request body, including the original request ID, on a
fresh connection. The retry kept inline output and omitted the wait.
The harness waited for completion by ID before counting executions.

| Agent receiving the retry | Agent credential | State | HTTP | Process ID | Total executions |
| --- | --- | --- | ---: | --- | ---: |
| Same process | Same | Retained | 200 | Original | 1 |
| Restarted agent | Same | Retained | 200 | Original | 1 |
| Replacement at the same address | Different, same CA | Empty | 201 | New | 2 |
| Replacement at the same address | Same certificate and key | Empty | 201 | New | 2 |
| Same process after renewal | New certificate and key, same CA | Retained | 200 | Original | 1 |
| Recovery | Same | Retained | 200 | Original | 1 |
| Recovery | Same | Empty | 201 | New | 2 |

The controller accepted the second 201 as success. From the controller's
perspective the original submission might never have arrived.

## First execution in recovery

Two further cases suppressed the original POST before sending it. The
normal agent had no process and the marker was absent. After switching
to recovery, the same retry loop received 201 and the helper ran once
in recovery with either state layout. A successful inspection of the
normal agent before submission did not prevent this transition.

## Real disconnect with the unmodified controller

Two more cases ran `uv run --locked controller.py` without the wrapper.
The helper wrote its marker and waited at a gate. After verifying a
running process, the harness killed the serving agent while the POST
was waiting. The controller logged a disconnect and a refused connection.
The harness released the helper and verified exit code zero in the
original runner journal before starting the recovery agent at the same
address with the same credentials.

Both invocations reported successful recovery and exited zero. With
shared state the CLI returned the original process ID and the file held
one line. With separate state it returned a different process ID for
the same request and the file held two lines. The CLI did not report
HTTP status. The table above uses the instrumented runs.

## Credentials and renewal

The harness separately made fresh `GET /v1/agent` requests using
[the rehearsal's certificate check](https://github.com/bhilton/remote-agent/blob/edf7cae2dd14af4a3acdfd1be5f8c689ed6aab7b/acceptance/rehearsal_test.go).
It compared the leaf against the fingerprint obtained at issuance,
in addition to verifying the certificate chain. This check was
independent of the Python retries.

- The original fingerprint rejected a different certificate from the
  same CA. It accepted a replacement using the same certificate and key,
  including when that replacement had independent state.
- Replacing the certificate and key on the running agent also caused
  the original fingerprint to fail. The separately provisioned new
  fingerprint succeeded. Chain validation alone accepted both changes.

A deployed controller would need an independent source of renewal
authorization. Learning a new fingerprint from the endpoint that just
failed verification would also accept a replacement.

## Can rescue start new work after damage?

The Go client completed one command in normal mode. With the agent
stopped, the harness removed only that process's `request.json`. The
recovery agent used the same credentials and received a fresh request
with a different ID.

| Recovery state | `request_index_complete` | Fresh submission | New executions |
| --- | --- | --- | ---: |
| Same directory | false | 503 `request_index_incomplete` | 0 |
| Separate empty directory | true | 201 | 1 |

The shared directory still allowed authenticated inspection. Its
refusal follows [ADR 0027](../adr/0027-start-requests.md). Independent
state isolated this particular failure but also lost replay protection
for normal-mode commands. Both directories used the same filesystem.
This says nothing about a full, missing or damaged volume.

## Scope

These observations concern SEC-5, SEC-6, PROC-2, REL-4, PLAT-4 and
OPS-4. The experiment changed the configured `boot_mode` and restarted
agents on one host. It did not reboot, reimage a disk, switch kernels,
move a network address between physical machines or exercise scheduler
policy. Both configurations could run the same harmless helper. No
disk management commands were used.

## How to handle a lost reply today

Provisioning and orchestration establish target assignment
([ADR 0008](../adr/0008-mutual-tls.md)). Verify the intended environment
before binding a new command to its inspected `instance_id`. Keep
`expected_instance_id`, the request ID and the body unchanged on replay.
A replacement can return the original process from retained state.
Its refusal of a stale start says nothing about an earlier attempt.

The [Python client](../../python/README.md#recover-a-lost-response)
makes one attempt per call. The [example controller](../adr/0045-first-controller.md)
decides when to retry. **If authorization has expired, observe only.**
A retry can start an unsent command on the original instance, even
after certificate renewal. Removal or expiry of the record can also
allow a second execution there.

See the [transition cases](2026-12-command-transition-ci.md) and
[lost HTTPS replies](2026-12-controller-recovery-ci.md) for current
regression coverage. If the normal index is damaged,
[independent recovery](../recovery.md) can collect accessible evidence.
Its own process index cannot establish the normal command's outcome.

## Repeat

The [temporary probe](https://github.com/bhilton/remote-agent/blob/12fdb878c603e12e0a162d7205934d917e28972b/acceptance/q79_probe_test.go)
is in the investigation's commit history. It asserts the observed
behavior, including unintended executions, so it stays out of the
regression suite. In a clean checkout of that probe revision with
Go, uv and Python 3.14 available, run from the repository root:

```sh
go test -tags q79_experiment -count=1 -timeout=3m -v \
  -run '^TestQ79(Continuity|Disconnect)$' ./acceptance
```

Require 11 cases under `TestQ79Continuity` and two under
`TestQ79Disconnect`. Compare the marker counts with the process and
request IDs in the log. Three consecutive runs produced the same
outcomes. The two cases with an unsent request log status zero to
indicate that no HTTP exchange occurred.
