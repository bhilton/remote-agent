# Clean installation on Ubuntu ARM64

On 2026-12-30 the [original walkthrough](https://github.com/bhilton/remote-agent/blob/360c15c56cb186fcac7b70bcd616ae5c573b92d8/docs/installation.md) passed in
a fresh Ubuntu 24.04.5 LTS ARM64 guest (Lima, VZ, plain mode). The guest
had no checkout, Go installation or workspace lockfile.

## Inputs

The host verified the binary and wheel from [v0.1.2](https://github.com/bhilton/remote-agent/releases/tag/v0.1.2)
(commit `697e90eff522c640487220fce7cfe5f810a222bd`) with
`gh release verify-asset`. After transfer the guest
reported the same SHA-256 digests.

| File | SHA-256 |
| --- | --- |
| `remote-agent-linux-arm64` | `c3831be5dfd1c9297aea277e308ff2b6b08effa673f7db0434af04144872f8c0` |
| `remote_agent_client-0.1.2-py3-none-any.whl` | `9f710b1802316bced588d3d7b1161f552527986598168326dbe3c79365c58407` |

The operator copied the [credential generator and verifier](https://github.com/bhilton/remote-agent/tree/360c15c56cb186fcac7b70bcd616ae5c573b92d8/examples/installation)
separately from the walkthrough revision (`360c15c`). Release asset
verification covered only the two files above. The guest installed
the wheel with uv 0.14.0 and CPython 3.14.11. Dependency resolution
for this run selected cryptography 51.0.1, urllib3
2.8.1, cffi 2.1.1 and pycparser 3.12.

## Observations

- The temporary service was active with delegation and process-only
  shutdown. The operator matched its PID to the listener file.
  Authenticated inspection confirmed the start time, ordinary account,
  platform, normal mode,
  version 0.1.2 and readiness for cgroup execution.
- The first command exited zero with complete stdout and stderr. On the
  second command the client timed out. The marker already contained one
  line. Listing before replay and repeating the submission both returned
  `01MB3R84R9GA9VJ7EERFWRHF56`. The recovered command exited zero with
  `recovered` on stdout and empty stderr. The marker still contained one
  line. Both commands reported confirmed cleanup.
- The operator tested a second credential set separately from the
  verifier. With only the agent CA swapped,
  inspection failed certificate verification. With only the client
  identity swapped, the agent rejected the unknown issuer. The original
  credentials still worked and the process list contained two records.
- Only the agent remained in the unit. Stopping it left the service
  inactive and its cgroup gone.

This covers recovery during retention on one serving instance. It does
not exercise a permanent installation, reboot, upgrade or other targets.

## Verify a release today

Use the [current guide](../installation.md) and its matching
[examples](../../examples/installation/). The verifier at `360c15c`
took only `--version`. The current verifier also requires `--pid` and
checks both credential rejection cases.

The [hosted procedure](../installation.md#verify-a-release-in-actions)
uses the selected stable tag for the binary and wheel and the workflow
commit on `main` for the examples. Record both revisions. The separate
[M10.4b runs](../plan.md#release-qualification) verified v0.1.3 and
v0.1.4 on Ubuntu x86-64 and ARM64 and Windows Server 2022 x86-64.
