# Portable acceptance and service recovery on Ubuntu 24.04

On 2027-01-01 UTC both Ubuntu guests passed the ordinary portable
suite and the separate service recovery case at
[730e091](https://github.com/bhilton/remote-agent/commit/730e0917a3af62c3dfc13c21485969f4a94adaf6).
This covers the x86-64 framework and service repeat and the two ARM64
upload ownership cases skipped in the [first run](2026-12-ubuntu-arm64-bundle.md)
(Q68, QA-1, PLAT-1, FILE-1, REL-4).

## Delivery

Build the [portable suite](../../acceptance/bundle/README.md#build-for-the-target)
from a clean checkout for each architecture. Copy the archive to a
private directory in a separate disposable guest. Check its SHA-256
against the builder's value before extraction. Match both
`revision.txt` and the revision printed by the suite to the source
commit. The hashes below identify these deliveries only.

| Ubuntu 24.04.5 guest | Kernel | Archive SHA-256 |
| --- | --- | --- |
| x86-64 | 7.0.0-1020-azure | `573cb9d997d191d615881d1e44a4fba294c67874c708df94931653dc2516d15a` |
| ARM64 | 6.8.0-163-generic | `b578ce02a9a247fd43ccdb16831ed7dcfdedbfbee5fa96e66e800b7e632e5dca` |

The [x86-64 run](https://github.com/bhilton/remote-agent/actions/runs/53089154220)
used a [separate build job](https://github.com/bhilton/remote-agent/blob/78a9dfb8e28cae8588ae51a557aad153d09ee2e6/.github/workflows/ubuntu-stage2.yml).
The target job on image 20261129.29.1 had no checkout. Only Bash and
tr were on the ordinary suite's PATH. The image can have Go installed
elsewhere. The service check used the normal elevated environment.

The macOS host built the ARM64 bundle and transferred it over SSH to
the isolated Lima guest without Go on PATH or a checkout. Both guests
used ext4 for /var/tmp and cgroup v2 for the service cases.

## Ordinary suite

Run as a nonroot user with at least two effective groups. Save verbose stdout,
stderr and exit status on the host. Check each required case explicitly
because both a skip and an empty selection can return success.

Both runs exited zero with empty stderr, final PASS, 175 top-level
passes and 12 top-level skips each. On both architectures these cases
passed in developer mode and with mutual TLS.

- `TestAgentDescribesItself` and `TestFileIsWrittenReadAndRemoved`
- `TestProcessOutlivesTheAgent`
- `TestFrameworkWorkflow`, including the deliberately failed command
  and collection of its evidence ([workflow](2026-12-framework-workflow.md))

The skips comprised five delegated cgroup tests, standalone containment,
three volume tests, two completion timing tests and the systemd case.
Only systemd was selected separately in this experiment. The framework
workflow used process groups in both modes. See [ADR 0022](../adr/0022-acceptance-harness.md)
for the separation of ordinary and disruptive tests.

### Ownership control

A default group and a preserved group can look identical. On ARM64
we first ran the two [ownership cases](../../acceptance/file_owner_unix_test.go)
with one group using `-test.v -test.run='^TestUpload.*Group'`.
Both explicitly skipped. A temporary supplementary
group let the same user assign a different group to the original file.
The following commands reproduce the second run from the guest directory
containing the private suite. Use a fresh group name on a disposable
guest. The trap removes only the group created here. The account's
persistent memberships stay unchanged.

```bash
set -eu
group=ra232probe
sudo groupadd "$group"
trap 'sudo groupdel "$group"' EXIT
extra=$(getent group "$group" | cut -d: -f3)
as_user=(sudo setpriv --reuid="$(id -u)" --regid="$(id -g)"
         --groups="$(id -g),$extra" --reset-env)
"${as_user[@]}" id -G
"${as_user[@]}" "$PWD/suite/acceptance.test" -test.v -test.timeout=10m
```

Both guests reported explicit passes for these cases.

- `TestUploadKeepsTheGroupOfAReplacedFile` verified the new contents
  and the original group on replacement.
- `TestUploadToALinkKeepsTheGroupOfTheFileItLedTo` verified that the
  replacement was a regular file with the target's group. The original
  target retained its contents and group.

## Service recovery

Run the [opt-in lifecycle case](../../acceptance/bundle/README.md#linux-service-restart-case)
using the same extracted suite with its bundled unit. On ARM64 we
returned to the original single-group account before this step.
Both runs exited zero with empty stderr and no skipped cases.

On each guest the root and ordinary services passed restart, stop
then start, and forced loss of the main process. For all six paths
we verified explicit passes for inherited, new process group and new
session children, request replay, a sibling command and stop. The root
placement-failure case also passed. These checks exercise replacement
on the same boot. They leave guest reboot, non-return, day-long command
continuity and Windows 10 validation separate.
