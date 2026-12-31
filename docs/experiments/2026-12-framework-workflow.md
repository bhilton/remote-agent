# Portable framework workflow on Ubuntu ARM64

On 2026-12-20 the [portable suite](../../acceptance/bundle/README.md)
ran from a fresh directory in a plain Lima VZ guest. The guest ran
Ubuntu 24.04.5 LTS, kernel `6.8.0-147-generic`, on ARM64. The test
account was unprivileged, the workspace was on ext4 and the guest had
neither Go on its search path nor a checkout in the test directory.

## Source and delivery

Both bundles came from clean revision
`44cc2b4d8c9bef8824a4282995fec7d32a77e1d5`. The host and guest
SHA-256 values for the Linux archive agreed before extraction. The
Windows archive contains the same revision in `revision.txt`. Its checksum
documents the build. Only the Ubuntu bundle ran in this experiment.

| Target | Archive SHA-256 |
| --- | --- |
| Linux ARM64 | `32983a534b4188a4aa661ddf78262f5f84db4ff6229acf5fea8f69c66511025a` |
| Windows x86-64 | `a82adae8d2e12a6e8a4fe681dba1e40f1e2fc5ec2ac5678b6a0ebd6910f50893` |

## Results

The unfiltered run used `-test.v -test.timeout=10m` and exited 0 with
empty stderr. Of 158 top-level tests, 152 passed and six skipped.

Both `TestFrameworkWorkflow/dev` and `TestFrameworkWorkflow/tls` passed.
The controller checked space for the workspace parent and agent state,
created an exclusive workspace and staged a 4 KiB binary input. Only
the fresh readiness line after the log checkpoint released the command.
The controller saved exit code 7, checked that the tar held exactly
`result.log` and `summary.txt` with their expected contents and resumed
the 4 MiB dump after retaining 65,537 bytes. It verified the saved
outcome and complete dump size and digest before removing the workspace.
The retained application log still held both runs.

| Skipped cases | Reason |
| --- | --- |
| `TestFullDiskUpload` | No full upload destination was supplied. |
| `TestFullStateVolume`, `TestFullStateInodes` | No dedicated state tmpfs was supplied. |
| `TestSystemdLifecycle` | Service installation was disabled for this ordinary run. |
| `TestUploadKeepsTheGroupOfAReplacedFile`, `TestUploadToALinkKeepsTheGroupOfTheFileItLedTo` | The guest account belonged to only one group. |

## Check the current workflow

The [Go acceptance case](../../acceptance/framework_test.go) checks the
development version, request index, containment availability and cleanup
readiness before staging. It binds the command to the inspected serving
instance. The framework interprets the readiness line (Q93). The portable
Linux case uses process groups. Verify [delegated containment](../../acceptance/bundle/README.md#linux-delegated-cgroup-tests)
and the [installed Python wheel](../../python/README.md#run-checks) separately.

All four hosted runners include this case in the
[portable checks](../../acceptance/bundle/check.sh). To repeat it, run the
unpacked suite with `-test.v -test.run='^TestFrameworkWorkflow$'`.
Match the reported revision to the build and require passes for both
`TestFrameworkWorkflow/dev` and `TestFrameworkWorkflow/tls`.

## Windows 10 follow-up

For a current comparison, build Linux ARM64 and Windows x86-64 bundles
from the same clean revision. Run the case on Ubuntu ARM64 and Windows 10
and record the [machine-specific checks](../plan.md#verify-the-combined-workflow).
The in-place clean variant remains pending until the Windows traversal
checks establish safe behavior and M7.20 implements it.
