# Headless Linux service lifecycle on Ubuntu ARM64

On 2026-12-16 (host local date), all three REL-4 cases passed on
Ubuntu 24.04.5 ARM64 with systemd 255 and cgroup v2 under Lima VZ.
The host built a Linux ARM64 portable bundle from
`a69e1c36d55661702051af78a560245d64f8163e`. The guest verified the
archive checksum and reported the same revision.

The case installed a private copy of the unit from the measured revision
per event with a single start command override for the bundled binary
and isolated configuration. It checked the loaded unit, root account,
kill mode and restart policy. The controller ran inside the guest,
outside the service, and contacted the real agent over loopback mutual TLS.

| Event | Observed recovery | Case duration |
| --- | --- | ---: |
| Restart unit | Replacement agent served requests | 0.65 s |
| Stop then start | Inactive with no main PID before explicit start | 0.69 s |
| Send SIGKILL to the main process | Automatic replacement without a start request | 5.81 s |

Durations include setup and cleanup. In each case the helper wrote a
marker before the disruption. A new agent on the same boot reported
the same process and request IDs as running. The original command and
runner were alive in the unit's cgroup with unchanged PIDs and start
ticks. After release the command exited with code zero and the captured
output contained exactly the two lines `before` and `after`.

A repeat at `a8566b810bf63a37488aab3aa15a475d4003fe9c` passed all
three cases with the shared client setup and independent cleanup
timeouts. The respective case durations were 0.66 s, 0.66 s and 5.75 s.

## Controls and limits

- Without the opt-in, the lifecycle case skipped.
- Removing `KillMode=process` from a separate copy failed the restart
  case on the effective value `control-group` before starting a workload.
- A two-second startup allowance expired during automatic recovery
  after the agent kill. After the restart delay elapsed there were no
  remaining test units, cgroups, agent or helper processes.
- With a one-nanosecond shutdown allowance on the repeat, the restart
  case passed. The explicit stop in the stop/start case timed out as
  intended. Independent cleanup left no test units, cgroups, agents or
  helpers after the restart delay.

The shipped start command and boot target were checked separately.
The case does not establish startup across a reboot, access to a desktop
session or operation from a persistent volume.

## Check the current service

Both measured revisions used `KillMode=process` without delegation.
The [shipped unit](../../deploy/systemd/remote-agent.service) also sets
`Delegate=yes` for [command containment](../adr/0051-linux-command-containment.md).
The timings above cover only the three root cases at those revisions.

Follow the [portable suite instructions](../../acceptance/bundle/README.md#linux-service-restart-case)
on a disposable Ubuntu machine. Check the reported revision and require
the full checklist there, including all three events under both root and
an ordinary account, child survival, replay, sibling and stop checks,
and the root placement failure case. Check installation directives
separately from the checkout without privileges.

```sh
go test -count=1 -v -run '^TestShippedSystemdUnit$' ./acceptance
```
