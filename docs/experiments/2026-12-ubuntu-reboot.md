# A forced restart of an Ubuntu ARM64 guest

## Question

Can the host establish a new kernel session on the same disposable
guest after interrupting a controlled workload? This measures the
environment needed by [ADR 0047](../adr/0047-disruptive-reboot-controller.md)
(QA-1, PLAT-1, REL-2). There is no remote-agent process in this experiment.
The [forced reboot with an agent](2026-12-ubuntu-rel2.md) evaluated
REL-2 for a running command on this guest.

## Run contract

Use an exclusively assigned, already running Ubuntu 24.04 ARM64 Lima
instance on VZ in plain mode. No concurrent management, cloning, rollback
or reassignment is allowed. A forced restart can lose guest data.
Only use a disposable guest. The host runs
`go run ./experiments/reboot run -instance NAME -helper FILE -evidence FILE`.
There is no default target. The helper is the prebuilt Linux ARM64
`testprog` from the [portable bundle](../../acceptance/bundle/README.md).
The caller records its source revision alongside the measurements.

1. Create a private, exclusive JSON Lines journal on the host. Check the
   instance and pin its existing SSH public host key independently of
   Lima's mutable files. Authenticate every observation on a new SSH
   connection. Require the exact instance name, loopback endpoint and
   fixed SSH host alias. Use only the private pin, disable global key
   fallback, key updates and connection sharing. The port can change.
   Stop on a trust error.
2. Transfer the helper into a new private guest directory, verify SHA-256
   and persist a fresh random run marker before starting the workload.
   Read the kernel boot ID from `/proc/sys/kernel/random/boot_id`.
3. Start a bounded transient system service with `systemd-run` as the
   ordinary guest user. Only creating this unit needs guest privilege.
   No installed unit, automatic restart or host service is involved.
   The helper listens on loopback and waits for an absent release file.
   Close the launching connection. On another connection require the
   listener to return the unique path for this run. A file alone could
   outlive the helper.
4. Journal assignment, key fingerprint, marker, helper digest, boot ID,
   successful probe, allowances and action intent before disruption.
   Abort on any missing prerequisite or evidence write error. Immediately
   launch `limactl restart --force NAME` once. A graceful shutdown could
   allow a runner to record an ordinary exit.
5. Observe the command asynchronously. Record bounded diagnostics, status,
   timings and independent recovery observations as they become available.
   Retry only transient observations with jittered exponential backoff
   from 1s to 10s. The old session can still answer during shutdown.
   No command exit or SSH outage establishes the event. An ambiguous
   command outcome must never trigger another restart.
6. Require the pinned key, the same persisted marker and a valid changed
   kernel boot ID. Record the result, even at expiry. Return zero only
   for a confirmed event with complete evidence. Report known setup or
   trust problems as infrastructure errors and insufficient observations
   as inconclusive. Missing state alone cannot establish a defect.
   Retry an unchanged boot ID within the budget. A nonzero command
   exit does not reverse independent confirmation. Journal the command
   outcome or bounded cleanup status before closing the file.

One monotonic `-recovery-timeout` (5m) covers the restart, observations
and delays. Bound each observation with `-request-timeout` (10s) and
the remaining budget. Bound setup too. The `-helper-timeout` (10m)
must still cover recovery after setup and the probe. Bound local command
cleanup and never initiate repair on timeout. Record elapsed times at
the final probe and launch so the gap is visible. An unrelated exit
in that interval cannot be ruled out. Neither the marker nor SSH
authentication establishes continuity of future HTTPS requests.

## Measurement on 2026-12-16

One run passed on the [M7.5 guest](2026-12-ubuntu-arm64-bundle.md)
with Lima 2.3.1, Ubuntu 24.04.5 and systemd 255. The helper came from
a clean build of `56daedb6e8588d5635132712b3a26349ecfcabad`. Its SHA-256
was `08ccc0ec3d51b38b9ff8f0b952877c22ceae8da3382c64e3ec9ba1ffef942e23`.
That revision identifies the helper only. The controller revision for
this measurement is unknown.
The host used the default allowances. Times below are relative to the
host starting the restart command, rounded from the journal.

| Elapsed | Host observation |
| ---: | --- |
| −0.163 ms | The final listener probe had succeeded over a fresh SSH connection. |
| 0 | The host requested one forced restart. Lima reported sending SIGKILL to the VZ driver and host agent. |
| 0.033 s | The original SSH port refused the connection. |
| 1.103 s | A new SSH port refused the connection. |
| 3.232 s | The new port still refused the connection. |
| 6.864 s | Lima exited successfully. |
| 7.764 s | The fourth observation authenticated the original key, verified the marker and returned a different kernel boot ID. |

The 0.163 ms gap measures host bookkeeping between logging the successful
probe and calling the process launcher. It does not measure when the VM
stopped. The workload could complete normally only if released or timed
out. Neither was expected in that interval. This run does not measure
physical power loss or establish that tracked process records survive it.

The measured run used the default SSH configuration without an
additional host key command. Separate tests cover disabling such a
command and cancelling a long helper checksum. These two safeguards
were checked without repeating the disruption.

The SSH port changed with the restart. Resolve it for each attempt while
keeping the original trust pin. One fast run gives no reason to shorten
the recovery budget or to wait for Lima to exit before observing the guest.
The experiment exercises local controls only. No production deployment
requires Lima or permission to start a transient system service.

## Repeat

Use the current controller and build the helper from the same clean
checkout with the repository Go version. Start the dedicated guest as
described in the [M7.5 guest setup](2026-12-ubuntu-arm64-bundle.md#prepare-the-guest).
Stop after inspecting the guest, before transferring the suite. Confirm its
assignment and trusted SSH key before running the following on the host.
Replace the example name with the disposable guest's name.

```sh
set -e
out=$(mktemp -d)
echo "$out"
git rev-parse HEAD >"$out/revision"
go run ./acceptance/bundle -target linux/arm64 -o "$out/bundle.tar.gz"
tar -xzf "$out/bundle.tar.gz" -C "$out" testprog
```

The next command forces one restart and can lose guest data.

```sh
go run ./experiments/reboot run -instance disposable-ubuntu \
    -helper "$out/testprog" -evidence "$out/run.jsonl"
```

Retain the host journal privately. It can contain local paths, guest
identifiers and management diagnostics. A nonzero exit calls for
inspection before any further action. Never retry a disruption on the
strength of a missing reply. The guest directory under `/var/tmp` is
specific to the run and remains on the disposable disk for inspection.
