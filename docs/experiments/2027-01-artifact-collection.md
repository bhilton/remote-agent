# Collecting artifacts after a partial failure

2027-01-02 UTC · FILE-1 through FILE-4 · Q95

**Group small, stable logs in a selected archive. Fetch large dumps and
reports that may still be locked separately.** The framework knows which
artifacts are required and which generation belongs to this test. The
existing [file operations](../adr/0032-file-access.md) supported this
split on all four systems.

## Recovery decisions

The [probe] expected 300 numbered logs, one required report and a 32 MiB
dump. An optional report was absent. A recursive listing reported all
305 regular files in the test directory, including the required report,
the producer script, a readiness marker and an excluded log. The listing
was complete even while the report was unreadable.

| Observation | What the framework could retain | Next action |
| --- | --- | --- |
| Archive including the unreadable report failed | No verified archive | Discard the partial tar. Start a narrower selection from byte zero. |
| Selected logs passed all checks | All 300 logs | Keep them while resolving the report and dump. |
| Direct read of the required report failed | The path and error code | After access returned, read just the seven-byte report. |
| Optional report returned 404 | A record of absence | Apply the test's optional-file policy. |
| Stable dump transfer interrupted | Saved prefix and expected end | Read the suffix by offset and verify the assembled file. |
| Dump changed between reads | Neither version from the mixed file | Reject it. Obtain the required generation or authorize a new one separately. |

The [producer] denied reads with Unix permissions or a Windows handle
that prevented shared reads. In each run the combined archive yielded
458,752 bytes before `AgentConnectionError`. The failure alone identified
neither the cause nor the member. A direct read returned 403
`permission_denied` on Linux and 409 `file_in_use` on Windows.
The experiment controlled the fault. Real interruptions can have other
causes. The same combined selection succeeded after release, returning
301 files. This was a control. Only the direct report retry was needed
once the logs had been verified.

The probe drained HTTP before parsing the tar in memory, rejected
duplicates and unexpected types, and compared every name and byte with
the expected set. Overlapping patterns selected each log once. The
excluded log and dump stayed out. A literal selection of the missing
optional path returned a valid empty tar. Treating that name as required
exposed the omission through the inventory check. See
[archive collection](../../python/README.md#collect-a-directory-archive)
and [interruption tests](../../python/tests/test_archive.py).

## Resuming the dump

The [downloader] flushed and synced 8,388,625 bytes, then exited abruptly
with the response still open. The parent knew the expected length
and contents independently. It read 25,165,807 more bytes from the saved offset.
All four stable downloads passed full-file SHA-256 verification.

In a second trial the producer replaced the source with a different file
of exactly the same length before the suffix request. The response and
assembled length looked valid on every platform. The resulting digest
matched neither generation. The [independent check][verify] reproduced
the exact mixture of the old prefix and new suffix. A fresh download
from zero verified the new generation only. If the test needs the
original and it is gone, the evidence remains incomplete.

Keep a stable source and a trusted expectation for the entire file.
A suffix checksum cannot validate a saved prefix. See the
[resume guide](../../python/README.md#resume-a-file-download) and the
[existing recovery case](../../acceptance/framework_test.go).

## Cost of collecting the logs

Each trial collected 300 files of 1,024 bytes each. Sequential reads
delivered 307,200 body bytes in 300 requests. One uncompressed tar
delivered 461,824 bytes including headers and padding, about 50% more.

| Controller and target | Individual reads, ms | Selected tar, ms |
| --- | ---: | ---: |
| Ubuntu 24.04 x86-64 loopback | 49.86 | 7.37 |
| Windows Server 2022 loopback | 166.67 | 17.49 |
| Windows Server 2025 loopback | 162.28 | 24.97 |
| macOS to Ubuntu 24.04 ARM64 VM | 117.51 | 7.66 |
| Same VM with 5 ms added to response packets | 2,301.70 | 17.40 |

These are controller monotonic medians of four warm trials per method,
alternating which ran first. The installed Python client used mutual TLS.
A socket audit recorded no new connections during the timed reads.
The measurements include in-memory validation and exclude setup, listing,
failed transfers and publication to disk. Only the log comparison was
repeated with Linux netem on the guest's service port. The delayed run
used the same files and a fresh, warmed client.

The [observations][data] and [replay instructions][source] cover a
disposable ARM64 VM and three [hosted jobs][run]. The probe measured
application bytes. Total network traffic and target resource costs
were outside its scope.
It did not compare parallel reads, cold caches or Windows 10. These
results extend the [archive measurements](2026-12-python-archives.md)
without setting a performance target.

[source]: https://github.com/bhilton/remote-agent/tree/ade01bbc5d51860f33bccfa05f49b431bcdf4659/artifacts
[probe]: https://github.com/bhilton/remote-agent/blob/ade01bbc5d51860f33bccfa05f49b431bcdf4659/artifacts/probe.py
[producer]: https://github.com/bhilton/remote-agent/blob/ade01bbc5d51860f33bccfa05f49b431bcdf4659/artifacts/producer.py
[downloader]: https://github.com/bhilton/remote-agent/blob/ade01bbc5d51860f33bccfa05f49b431bcdf4659/artifacts/interrupt.py
[verify]: https://github.com/bhilton/remote-agent/blob/ade01bbc5d51860f33bccfa05f49b431bcdf4659/artifacts/data/verify.py
[data]: https://github.com/bhilton/remote-agent/tree/ade01bbc5d51860f33bccfa05f49b431bcdf4659/artifacts/data
[run]: https://github.com/bhilton/remote-agent/actions/runs/53237265462
