# Unattended service startup after an Ubuntu ARM64 reboot

**M7.15 passed on 2026-12-17.** The host ran `TestUbuntuServiceBoot`
once on Ubuntu 24.04.5 ARM64, kernel 6.8.0-147-generic, systemd 255,
under Lima VZ in plain mode. The controller, agent, helper and
[shipped unit](../adr/0048-headless-linux-service.md) came from
`c634262fd69cf8bb302fab158ed46797b63a3576`.

## Evidence

The controller installed a byte-identical copy of the unit under a
unique name and enabled it for `multi-user.target`. Only `ExecStart`
was overridden to use a private binary and configuration. The service
ran as root. On both boots its main PID owned the state lock and the
advertised loopback listener. The controller checked the effective
unit settings and authenticated the agent over mutual TLS.

The helper appended one line to a file, wrote `retained` to stdout
and exited with code 6 before shutdown. Completing it first isolates
recovery of a recorded outcome from the [running command case](2026-12-ubuntu-graceful.md).

The guest acknowledged one `systemctl reboot`. The original boot's
persistent journal showed PID 1 successfully stopping `multi-user.target`
149 ms after the final guest clock sample. The host confirmed the pinned
SSH key, persistent marker and changed kernel boot ID 6.64 seconds after
recording reboot intent. The new boot's journal showed one service start.
The controller observed a new systemd invocation and a changed agent
boot ID without starting a recovery agent.

| Observation | Result |
| --- | --- |
| Initial submission | HTTP 201, exit 6, one marker line |
| Lookup by original ID after reboot | Same process and request IDs, finish time, exit 6 and stdout, one line |
| Identical submission | HTTP 200, same IDs, finish time, exit 6 and stdout, still one line |
| New request | HTTP 201, different process ID, exit 0 |

Cleanup disabled and stopped the service. An independent check found
no unit, drop-in, enablement link or private directory. This single run
covers an orderly reboot on this guest. It establishes no timing target
or result for a hard reset, desktop login or another architecture.

## Repeat

The measured unit did not set `Delegate=yes`. Today's
[boot check](../../acceptance/ubuntu_service_install_test.go) requires
that setting on the enabled service. A new run checks the unit from
the supplied bundle. The recorded result covers only the revision above.

**This case enables a root service and reboots the guest.** Use an
exclusively assigned disposable guest. Prevent concurrent management,
rollback and reassignment. [Prepare the host](2026-12-ubuntu-rehearsal.md#prepare-the-host)
through bundle extraction from a clean checkout. The guest also needs
noninteractive root shell access via sudo, a persistent system journal,
Python 3, `ss` and `lslocks`. Keep the evidence file outside the checkout.
Replace `disposable-ubuntu` with the assigned instance.

```sh
go test -count=1 -v -timeout=10m -run '^TestUbuntuServiceBoot$' ./acceptance \
    -args -service-boot-instance disposable-ubuntu \
    -reboot-bundle "$out/bundle" -reboot-evidence "$out/boot.jsonl"
```

Verify that `TestUbuntuServiceBoot` passed and the private host journal
shows the expected revision, `simulated` false, a complete measurement,
a passed verdict and successful cleanup. Never retry an ambiguous
submission, launch or reboot. If continuity is uncertain the enabled
service and credentials may remain. Verify the assignment independently
before further guest operations.
