# Portable acceptance suite

Use this suite to test a target without installing Go or copying a
checkout there. The [historical compatibility checks](../../docs/state-compatibility.md)
run separately from source.

## Build for the target

Use Git and the Go version in [go.mod](../../go.mod). From the repository
root, check that `git status --porcelain --untracked-files=all` prints
nothing. Untracked files can affect the build without appearing in the
recorded revision. Choose a new archive path outside the checkout on a
filesystem supporting hard links. For Ubuntu ARM64, run this on a Mac
or Linux host.

```sh
go run ./acceptance/bundle -target linux/arm64 -o /tmp/acceptance-linux-arm64.tar.gz
```

For other targets, change both `-target` and the archive name. Use
`linux/amd64` for Ubuntu x86-64, `windows/amd64` for Windows x86-64
or `darwin/arm64` for development on Apple silicon. The builder
checks imports and dependencies, builds without cgo and checks the
checkout again before publishing. It refuses to replace an existing file.

## Run on the target

Transfer the archive to the target. Run the extraction commands from
the directory containing the archive, using the filename you chose.
Extract into a fresh directory and preserve executable permissions.
Alternatively deliver the extracted tree. The target needs its ordinary
system tools (including Bash on Unix), writable temporary storage and
permission to start processes and listen on local ports. It needs
neither a Go installation nor a checkout.

```sh
mkdir suite
tar -xzf acceptance-linux-arm64.tar.gz -C suite
./suite/acceptance.test -test.v -test.timeout=10m
```

On Windows, extract the `windows/amd64` archive into a fresh `suite`
directory and run the executable from PowerShell.

```powershell
.\suite\acceptance.test.exe -test.v -test.timeout=10m
```

Capture stdout, stderr and the process exit status. The suite prints
the revision and checks the files beside the executable before running
cases. A nonzero status indicates a setup or test failure. With
`-test.run`, check that the expected cases ran because Go accepts an
empty selection. For example, use `-test.run '^TestAgentDescribesItself$'`
for a developer-mode and TLS check. The suite timeout bounds the run.
It does not extend individual agent and helper waits.

To exercise workspace preparation, log readiness and artifact recovery
together, select `-test.run '^TestFrameworkWorkflow$' -test.v`. Check
that both `dev` and `tls` pass. The tracked helper deliberately exits 7
so the controller must collect evidence for a failed command.

Use `-test.short` to skip listeners on all interfaces.
[Hosted CI](../../.github/workflows/ci.yml) uses [check.sh](check.sh)
to run the full ordinary selection on Ubuntu x86-64 and selected cases
on the other runners. All four test runners qualify completion latency
separately to avoid contention from concurrent tests.

## Optional tests on disposable targets

Keep storage exhaustion, cgroup and systemd tests opt-in. Follow the
Linux setup instructions below before exercising containment or installing
test services. Leave
`REMOTE_AGENT_FULL_DISK` unset unless a disposable, already full test
volume is available. Platform-specific skips still apply. Python and
performance exercises run separately. Cases that interrupt the guest
itself require an external observer ([ADR 0022](../../docs/adr/0022-acceptance-harness.md)).

The Linux `TestFullStateVolume` and `TestFullStateInodes` cases fill
their own state volume.
Set `REMOTE_AGENT_STATE_TMPFS` only to the absolute path of an empty,
dedicated 4 MiB tmpfs with `nr_inodes=48` on a disposable guest.
Keep temporary files on another volume. Run `TestFullDiskUpload`
separately because it needs an already full destination. See the
[guest instructions](../../docs/experiments/2026-12-ubuntu-full-state.md#repeat).

## Qualify completion latency

On an otherwise idle target with responsive storage and a stable clock,
run this case alone. Use the extracted binary with the same flags on
Windows, adding `.exe` to its name.

```sh
./suite/acceptance.test -test.v -test.count=5 -test.timeout=2m \
    -test.run='^TestProcessCompletionLatency$' -qualify-proc9
```

Check for five passes each of `dev` and `tls`. Keep every sample from
the verbose log, including misses. The interval starts at the recorded
`finished_at` and includes journal publication, runner cleanup and
delivery over loopback. Each sample must be within one second (PROC-9).
The ordinary suite exercises the same waiting request under concurrent
load with a watchdog for missed notification. A storage stall can
delay completion even while the agent answers other requests.

### Measure completion under load

For M4, follow the isolated idle check with this separate experiment on
the same target. Use a disposable scratch directory on the test volume
for the suite's temporary files. Set `TMPDIR` on Ubuntu or `TMP` and
`TEMP` on Windows before running either phase. Keep the clock stable.
On Windows add `.exe` and quote each dotted flag.

```sh
./suite/acceptance.test -test.v -test.count=20 -test.timeout=10m \
    -test.run='^TestProcessCompletionUnderLoad$' -measure-proc9-load
```

Require 20 passing samples for each combination of dev and tls with
download and disk. Save the verbose output even if a trial fails.
Download repeatedly reads an 8 MiB file through the same agent. Disk
overwrites and flushes a private 256 KiB file with a 10 ms pause
between writes. Each worker completes an operation before the wait,
makes progress between sending the request and opening the gate, and
completes another operation started after the reply. These controls
cannot prove that I/O coincided with the precise instant of exit.

The check uses one pending request and verifies the command outcome
exactly as in the idle case. Keep every measured delay,
including those over one second. A negative interval calls the clock
into question. Report the median, nearest-rank p95, maximum and count
over one second separately for each mode and load. Only the isolated
idle case enforces the one-second target (ADR 0016).

## Running on a slow target

Choose a suite timeout large enough for all selected cases. To allow
more time for individual operations, pass any of these flags directly
to the extracted suite. For example, a helper can wait at a gate while
the case stops an agent and starts another, so allow time for both.

```sh
./suite/acceptance.test -test.timeout=30m -startup-timeout=2m \
    -shutdown-timeout=1m -request-timeout=2m -process-timeout=3m -helper-timeout=5m
```

From a checkout, put suite flags after `-args` and select the acceptance
package alone so other test binaries do not receive them.

```sh
go test -count=1 -timeout=30m ./acceptance -args -startup-timeout=2m -helper-timeout=5m
```

| Flag | What it limits | When omitted |
| --- | --- | --- |
| `-startup-timeout` | Discover the listen file, then reach the API | 30s for each phase |
| `-shutdown-timeout` | Stop the agent or observe refusal to start | 30s |
| `-request-timeout` | Connect, negotiate TLS and exchange a request, including streamed data | 10s to 60s depending on the operation |
| `-process-timeout` | Observe process start, completion or removal by age | 60s for each |
| `-helper-timeout` | Observe a marker, identify a helper, wait for Windows job members to exit after runner loss or wait at a gate | 10s each for identity dial, read and job exit, 60s per marker or gate |

Use a positive Go duration up to `24h`, such as `90s` or `1m30s`.
An explicit value replaces all allowances in its row. A request made
during startup or process observation also has to fit in the remaining
time for that operation. Retries share that time. Long polls keep their
API parameters and command deadlines stay unchanged. A short request
limit can therefore interrupt a deliberate wait.

With a suite deadline, each case sets aside the smaller of 10s and 10%
of the remaining time for reporting and cleanup. On expiry, check test
output for the operation, timing and last available observation. Agent
stderr is limited to its last 16 KiB.

## Linux delegated cgroup tests

To reproduce the Ubuntu CI check on one disposable Ubuntu 24.04 host,
use a trusted clean checkout, systemd with cgroup v2 and an ordinary
account with noninteractive sudo access. Build as that account. The
check runs the binaries as both that account and root, so keep them
and the script protected from other users.

```sh
set -eu
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
go run ./acceptance/bundle -target "linux/$(go env GOARCH)" -o "$dir/suite.tar.gz"
tar -xzf "$dir/suite.tar.gz" -C "$dir"
CGO_ENABLED=0 go test -c -o "$dir/" ./internal/runner ./internal/cgroup ./internal/cli
bash acceptance/bundle/check-cgroups.sh delegated "$dir"
```

Each account gets a separate transient service with `Delegate=yes`.
The script requires passes for the probe, ownership, runner and five
portable cases, including the runner and controller subtests. It checks
for surviving processes and child cgroups before systemd can remove
them. The shipped unit has a separate lifecycle check below.

For a separate target without Go, copy the script and the directory
of built binaries and run the last command there with the target paths.
With only the extracted portable archive, run the following subset
inside a disposable delegated cgroup v2 service as the service account.

```sh
REMOTE_AGENT_CGROUP=1 ./suite/acceptance.test -test.v -test.count=1 -test.parallel=8 \
    -test.timeout=4m -test.run='^TestCgroup(Lifecycle|Retention|Recovery|ReplacedLock|ConcurrentAdmission)$'
```

Require all five cases to pass. Check `inherited`, `new_group` and
`new_session` under each lifecycle scenario (graceful, forced, zero
grace, deadline, exit and mixed), retention and recovery. Check
`controller` and `controller#01` through `controller#07` under concurrent
admission.

## Linux standalone tests without delegation

Use the same disposable host and ordinary account. With the script
and the extracted Linux bundle alone, run

```sh
bash acceptance/bundle/check-cgroups.sh standalone ./suite
```

The service runs the harness with `Delegate=no`. The harness verifies
that the account cannot create a child cgroup and launches the agent
directly. A root account could still have permission to create groups.
The check fails if the account has access, if a case skips or if the
service has survivors before teardown.

To run just the portable case in an already restricted cgroup v2
environment, use an ordinary account and opt in explicitly.

```sh
REMOTE_AGENT_NO_DELEGATION=1 ./suite/acceptance.test -test.v -test.count=1 \
    -test.timeout=4m -test.run='^TestStandaloneContainment$'
```

Require passes for `lifecycle`, `normal_cgroup`, `dev_default` and
`dev_cgroup`. The lifecycle uses mutual TLS and one state directory.
It checks that a failed default probe blocks new commands while the
controller can still manage earlier work. Explicit process groups allow
the controller to retry a refused request. Only the script verifies
the service settings and checks for survivors.

## Linux service restart case

Linux bundles include the matching systemd unit. Ordinary suite runs skip
this privileged case. Use a disposable Ubuntu 24.04 host with systemd,
cgroup v2 and a trusted bundle protected from other users. Invoke the
following command from an ordinary account with a private primary group
and sudo access. The shell captures both IDs before elevating the test
controller. The service runs its staged binaries from `/var/tmp`, which must allow execution.

```sh
sudo env REMOTE_AGENT_SYSTEMD=1 REMOTE_AGENT_SYSTEMD_UID="$(id -u)" \
    REMOTE_AGENT_SYSTEMD_GID="$(id -g)" ./suite/acceptance.test -test.v \
    -test.timeout=5m -test.run='^TestSystemdLifecycle$'
```

Require passes for `restart`, `stop-start` and `kill-main` both directly
under `TestSystemdLifecycle` (root) and under `ordinary`. Each case
installs a uniquely named copy of the shipped unit in `/run/systemd/system`
and overrides the start command for loopback mutual TLS and isolated
state. The ordinary service also overrides `User` and `Group`. Both
inherit the shipped delegation and restart policy.

Under each event require `inherited`, `new_group` and `new_session` for
the three children, plus `replay`, `sibling` and `stop`. The controller
checks that the original tree survives, output spans the replacement
and a repeated request causes no second execution. It starts and stops
a separate command while the tree is live, then stops the tree. Only
`kill-main` requires escalation for a child that ignores the graceful
signal. Both commands must have confirmed cleanup and only the agent
may remain before teardown.

Also require `placement-failure` under root. This case temporarily sets
the test unit's `cgroup.max.descendants` to zero after startup. Failed
placement must prevent execution and preserve the request ID.
Cleanup stops each unit, clears any surviving processes in its cgroup
and removes temporary files.
