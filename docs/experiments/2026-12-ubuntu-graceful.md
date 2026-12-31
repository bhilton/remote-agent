# Orderly reboot with a running Ubuntu ARM64 command

Both runs recovered exit 143. The [Q88 rerun](#q88-rerun) passed because
recovery must preserve a recorded final outcome. Both runs predate
delegation on the transient agent unit.

## M7.9 measurement

On 2026-12-16 the host ran `TestUbuntuGracefulReboot` once on Ubuntu
24.04.5 ARM64 with systemd 255 under Lima VZ in plain mode. The controller,
agent and helper came from `46b1914041bf763203ac46cc651eed17a0c80314`.
The measurement completed. **REL-2 failed.** The original runner recorded
`exited` with code 143. The case at that revision required
`interrupted` with reason `reboot` for these boot identities.

### Evidence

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
a different path.

## Q88 rerun

On 2026-12-16 the host repeated the case once on the same Ubuntu ARM64
guest with the controller, agent and helper built from
`89106a875f105e98050c1f5ee4966b58b6541c5a`. **The measurement completed
and REL-2 passed.** The agent again reported `exited` with code 143.
[Q88](../adr/0003-single-process-no-resume.md) preserves a recorded
outcome during recovery. The production agent code was unchanged.

The guest acknowledged one reboot request. The original boot's journal
recorded PID 1 stopping `multi-user.target` successfully 139 ms after
the final probe sample. At 159 ms systemd reported both the runner and
helper still running as the agent unit stopped.

About 8.53 seconds after recording intent the host confirmed the pinned
SSH key, matching marker and changed kernel UUID. It launched one recovery
agent and verified a changed agent boot ID. The authenticated lookup
returned the original process and request IDs, a completion time and
no interruption reason. The controller marked the reason `not_applicable`,
stopped the recovery unit and removed the credentials and run directory.

The [orderly reboot case](../adr/0047-disruptive-reboot-controller.md)
accepts interruption or an exit of 143 or 137 without an interruption
reason. This restriction applies only to the gated helper in this case.
Simulated reboot checks compare the public API results before and after
recovery for known exits of 0, 5 and 143. The real run did not exercise
exit 137 or establish which signal ended the command.

## Repeat

[Prepare the host](2026-12-ubuntu-rehearsal.md#prepare-the-host)
with an exclusively assigned disposable guest.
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
case ran with `simulated` false. Require a complete measurement, a
passing verdict and successful cleanup. A complete measurement can
fail the test. Never retry an uncertain reboot or launch. Verify
assignment before inspecting any retained guest files.
