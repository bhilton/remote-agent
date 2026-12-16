# Orderly reboot with a running Ubuntu ARM64 command

On 2026-12-16 the host ran `TestUbuntuGracefulReboot` once on Ubuntu
24.04.5 ARM64 with systemd 255 under Lima VZ in plain mode. The controller,
agent and helper came from `46b1914041bf763203ac46cc651eed17a0c80314`.
The measurement completed. **REL-2 failed.** The original runner recorded
`exited` with code 143. The [reboot case](../adr/0047-disruptive-reboot-controller.md)
requires `interrupted` with reason `reboot` for these boot identities.

## Evidence

The agent ran as an ordinary user under a transient system unit with
`KillMode=process` and `Restart=no`. Over pinned mutual TLS the host
submitted the helper once and observed it advance from `accepted` to
`running`. Over SSH it verified the listener, agent unit and active
`multi-user.target`. The guest acknowledged one `sudo -n systemctl reboot`.

The following times use the original guest's monotonic clock relative to
the sample after the final probe. Journal timestamps measure receipt.

| Elapsed | Observation |
| ---: | --- |
| 0 | The host sampled the guest clock at 481125739 microseconds. |
| 137 ms | PID 1 recorded a successful stop of `multi-user.target`. |
| 143 ms | systemd began stopping the agent unit. |
| 160 ms | systemd reported the runner and helper still running and the unit stopped. |

The pinned SSH key, persistent marker and changed kernel UUID confirmed
the same guest in a new kernel session about 8.44 seconds after the host
recorded intent. The host started one recovery agent on the original
state. Its boot ID changed. A fresh authenticated lookup returned the
same process and request IDs, state `finished`, outcome `exited`, code
143 and no interruption reason. The process finding failed and the
reason was unverified. Cleanup stopped the recovery unit and removed
credentials. The failed run's directory was retained for diagnosis.

After the test, a read-only check of the retained records matched both
PIDs in `runner.ndjson` to the unit journal. The runner's finish event
recorded code 143 about 663 ms after its start event. There was no
`verdict.json`, stop request or gate release. The recovery agent read
an existing outcome. [ADR 0029](../adr/0029-runner-lock-and-control-files.md)
describes how the agent settles a missing outcome.

On Unix the [runner](../../internal/runner/platform_unix.go) maps signal
termination to 128 plus the signal number. Code 143 is consistent with
SIGTERM. The number alone cannot prove the cause. This run establishes
entry into orderly shutdown and one possible ordering of events. It
cannot establish the frequency of that ordering or the behavior of the
shipped service. The [forced restart](2026-12-ubuntu-rel2.md) exercised
a different path. Q88 tracks the discrepancy.

## Repeat

Follow the [rehearsal instructions](2026-12-ubuntu-rehearsal.md#repeat)
through bundle extraction. Use an exclusively assigned disposable guest.
The test reboots it. Prevent other management, rollback or reassignment.
Require Python 3 for the monotonic clock, an active `multi-user.target`,
a persistent system journal and noninteractive sudo permission to query
it and request a reboot. Replace the example name with the assigned guest.

```sh
go test -count=1 -v -timeout=10m -run '^TestUbuntuGracefulReboot$' ./acceptance \
    -args -graceful-reboot-instance disposable-ubuntu \
    -reboot-bundle "$out/bundle" -reboot-evidence "$out/graceful.jsonl"
```

Use a fresh private evidence file outside the checkout. Check that the
case ran with `simulated` false. Inspect the measurement, verdict and
cleanup separately. A complete measurement can fail the test. Never retry
an uncertain reboot or launch. Verify assignment before inspecting any
retained guest files.
