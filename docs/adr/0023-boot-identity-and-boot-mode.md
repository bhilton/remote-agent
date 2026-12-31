# 0023. Boot identity is the kernel session; boot mode is detected or configured

- **Status:** accepted
- **Date:** 2026-12-07

## Context
At startup the agent must tell a system reboot from an agent-only restart
(ADR 0003). Resuming from hibernation is not a reboot. State can be visible to
more than one operating system (ADR 0010). The clock of a SUT cannot be
trusted: it jumps when time is synchronized, and it can reset at every boot
when the clock battery is dead. The agent also reports whether the system is
in normal, safe or recovery mode.

## Decision
**Boot identity.** An opaque string that identifies the running kernel
session. Two identities are compared for exact equality and in no other way.

The source on each operating system must:
- differ between any two boots of the machine, whichever operating system is
  started;
- stay the same across sleep and hibernation;
- not change when the clock is set;
- be readable by a standard user (PRIV-1) and without cgo (ADR 0011).

Sources:
- Linux: `/proc/sys/kernel/random/boot_id`.
- macOS: the `kern.bootsessionuuid` system value.
- Windows: the boot time that the kernel recorded, read as stored and not
  computed from the current time and the uptime. The kernel keeps two values
  (`SystemTimeOfDayInformation`): a boot time, which it moves by the same
  amount whenever the clock is set, and a bias that holds the sum of those
  moves. The identity is the boot time minus the bias, which is the boot
  time as it was first recorded.

A test sets the clock of a hosted Windows Server machine forward by ten
minutes and back. The boot time follows the clock, the bias takes up the
difference, and the identity stays the same. On that machine the bias was
already different from zero before the test, from the clock's own
synchronization.

The string starts with the operating system's name, so identities from
different operating systems never match. In developer mode,
`developer.boot_id` replaces the detected value (ADR 0015).

**Windows fast startup.** A shutdown with fast startup hibernates the kernel
session instead of ending it, so the next power-on has the same boot identity.
If a runner disappears without a final outcome, the agent reports
`interrupted` with reason `runner_lost`. A recorded outcome stands.
Disable fast startup if shutdown must end the kernel session.

**Boot mode.** One of `normal`, `safe` and `recovery`.
- On Windows it is `safe` when the operating system reports a safe-mode boot
  (`GetSystemMetrics(SM_CLEANBOOT)`).
- A `boot_mode` setting in the configuration file overrides detection. This is
  how a recovery environment is marked. There is no general way to recognize
  one, and it already has a configuration file of its own
  ([ADR 0019](0019-configuration.md)).
- Otherwise it is `normal`.

**Reporting.** `GET /v1/agent` carries `boot_id` and `boot_mode`. The
planned startup notification also needs them (M9). Each request record
holds the boot identity at acceptance for comparison during settlement
([ADR 0029](0029-runner-lock-and-control-files.md)).

**No identity.** When the source cannot be read, the agent logs an error and
serves without an identity: `boot_id` is then empty, and a restart of the
system is reported as a lost runner. Refusing to start would take away the
only way to look at the machine.

## Alternatives considered
- **Boot time computed as the current time minus the uptime.** It moves when
  the clock is set, so comparing needs a tolerance. With a tolerance, two
  boots of a machine whose clock resets to the same time look alike. Without
  one, a clock step looks like a reboot.
- **A marker file in a place that is cleared at boot.** Windows has no such
  place that a standard user can write.
- **Detecting a recovery environment from the kernel command line or the
  mounted root.** These signs differ between distributions.

## Consequences
- A live runner or a recorded outcome takes precedence over boot
  identity. A mistaken comparison can change the interruption reason
  only when both are absent (ADR 0029).
- Clients treat `boot_id` as opaque.
- A recovery environment whose configuration does not say so reports
  `normal`.
- Not measured on a real machine: Windows 10 itself, a standard user reading
  the Windows source, hibernation, and fast startup (Q52).
