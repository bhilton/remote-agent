# Host evidence while an Ubuntu guest stays offline

On 2026-12-16 (host local date) the external controller ran
`TestUbuntuNonReturn` once on Ubuntu 24.04.5 ARM64 under Lima 2.3.1
in VZ plain mode. The controller, agent and helper came from
`469472bf8840397b552154d468a33d57cd2eb708`.

**The controller passed.** It retained the evidence and closed the
host journal while the guest was offline. The process outcome remained
unverified and REL-2 was inconclusive. The case checks the observer
(QA-1, PLAT-1, [ADR 0022](../adr/0022-acceptance-harness.md)).
It cannot establish a kernel hang or how much guest data survived.

## Evidence

The host pinned the assigned guest's SSH key, provisioned a private run
directory and started a transient service. Over mutual TLS it observed
the agent, submitted one command and saw the process advance from
`accepted` to `running`. An independent probe verified the gated helper
and the original service. The host recorded the identities, run marker
and expectations before requesting one forced stop.

Times are relative to the host recording stop intent, rounded to
milliseconds. The stop command and status checks ran independently.

| Elapsed | Host observation |
|---|---|
| 0.027 s | Lima still reported `Running`. |
| 0.028 s | The stop command returned successfully. |
| 1.166 s | Lima first reported `Stopped`. |
| 3.336, 7.605, 16.129 and 26.185 s | Each subsequent check reported `Stopped`. |
| 30.004 s | After recovery expiry the host recorded the final result. |

The initial observation preceded confirmation of the stop. No later
observation showed a return. A brief return between checks could go
undetected. The host made no recovery launch or gate release. The
journal identified the directory and credentials that remained.

## Separate restoration

Before starting the guest, the host verified the closed journal,
recorded its checksum and checked the assigned instance was stopped.
After starting it, the host authenticated SSH against the original
public key, matched the persistent marker, confirmed a new kernel
session and checked that the original unit was inactive. It removed
only the verified run directory including credentials, confirmed its
absence and returned the guest to its initial stopped state. The host
journal checksum was unchanged.

## Repeat

[Prepare the host](2026-12-ubuntu-rehearsal.md#prepare-the-host)
with an exclusively assigned disposable guest.
**A forced stop can lose guest data.** Prevent concurrent management,
automatic startup, cloning, rollback and reassignment. Save a private
copy of the trusted SSH public key outside the checkout before the run.
Lima can rewrite its known-hosts file when the port changes.

Replace the example name with the assigned instance. Use a fresh private
evidence path. The 30-second budget includes the stop and all observations.

```sh
go test -count=1 -v -timeout=4m -run '^TestUbuntuNonReturn$' ./acceptance \
    -args -force-stop-instance disposable-ubuntu \
    -reboot-bundle "$out/bundle" -reboot-evidence "$out/nonreturn.jsonl" \
    -recovery-timeout=30s
```

Check that the named case ran, `simulated` is false and the journal
ends in a result. Verify assignment, revision, workload, probe, single
stop intent, status sequence and elapsed time. Expect `controller` to be
`passed`, `rel_2` to be `inconclusive` and `process` to be `unverified`.
Never repeat an uncertain stop. Leave the guest offline until the host
has finalized its verdict and closed the journal. Follow the
[separate restoration](#separate-restoration) procedure. Match the
saved key fingerprint to the journal and use that key to authenticate
the returning guest. If assignment or marker verification fails, leave
the guest files untouched and report what remains.
