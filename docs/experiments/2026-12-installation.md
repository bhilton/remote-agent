# Clean installation on Ubuntu ARM64

On 2026-12-30 the [operator walkthrough](../installation.md) passed in
a fresh Ubuntu 24.04.5 LTS ARM64 guest (Lima, VZ, plain mode). The guest
had no checkout, Go installation or workspace lockfile.

## Inputs

On the host, verified both [v0.1.2 assets](https://github.com/bhilton/remote-agent/releases/tag/v0.1.2)
with `gh release verify-asset` at commit
`697e90eff522c640487220fce7cfe5f810a222bd`. After transfer the guest
reported the same SHA-256 digests.

| File | SHA-256 |
| --- | --- |
| `remote-agent-linux-arm64` | `c3831be5dfd1c9297aea277e308ff2b6b08effa673f7db0434af04144872f8c0` |
| `remote_agent_client-0.1.2-py3-none-any.whl` | `9f710b1802316bced588d3d7b1161f552527986598168326dbe3c79365c58407` |

Copied the [two examples](../../examples/installation/) from the guide's
revision separately. Installed the wheel with uv 0.14.0 and CPython
3.14.11. Dependency resolution selected cryptography 51.0.1, urllib3
2.8.1, cffi 2.1.1 and pycparser 3.12.

## Observations

- The temporary service was active with delegation and process-only
  shutdown. Its PID matched the listener file. Authenticated inspection
  confirmed the start time, ordinary account, platform, normal mode,
  version 0.1.2 and readiness for cgroup execution.
- The first command exited zero with complete stdout and stderr. On the
  second command the client timed out. The marker already contained one
  line. Listing before replay and repeating the submission both returned
  `01MB3R84R9GA9VJ7EERFWRHF56`. The recovered command exited zero with
  `recovered` on stdout and empty stderr. The marker still contained one
  line. Both commands reported confirmed cleanup.
- Generated a second credential set. With only the agent CA swapped,
  inspection failed certificate verification. With only the client
  identity swapped, the agent rejected the unknown issuer. The original
  credentials still worked and the process list contained two records.
- Only the agent remained in the unit. Stopping it left the service
  inactive and its cgroup gone.

This covers recovery during retention on one serving instance. It does
not exercise a permanent installation, reboot, upgrade or other targets.
