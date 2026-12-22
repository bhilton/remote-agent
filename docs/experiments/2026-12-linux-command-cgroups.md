# A private Linux cgroup for each command (Q51.1)

On 2026-12-22 UTC a temporary runner prototype stopped children that
changed process groups or started new sessions. All 60 cases requiring
cleanup ended without a surviving child. All 12 intentional retention
cases kept the child alive. The runner also survived a service restart
and stopped its command on request afterwards.

This is feasibility evidence for PROC-5, PROC-6, PROC-11, PRIV-1 and
REL-4. The shipped runner still uses process groups and has the
[measured escape](2026-12-linux-process-tree.md). Q51 remains open.

## What ran

Build the control from an archive of `b802895cca3581085e9459bb50c88441e02c2164`
with Go 1.27.5 and `CGO_ENABLED=0 GOOS=linux GOARCH=arm64`. The prototype
used a second build with two scratch changes. The experiment retained
the existing [supervision loop](../../internal/runner/supervise.go),
journal, public API and runner lock.

1. In [command startup](../../internal/runner/command.go), before
   `cmd.Start`, create a fresh `q51-<process ID>` directory under the
   runner's own service cgroup. Resolve the unified path in
   `/proc/self/cgroup` under `/sys/fs/cgroup`, restricted to the private
   test services. Keep the runner outside the new leaf. Open the directory
   and set `Setpgid: true`, `UseCgroupFD: true` and `CgroupFD` to the
   open descriptor in `syscall.SysProcAttr`. This places the command
   inside the leaf at creation, before it can fork. Close the descriptor
   after the start attempt and remove the leaf on failure. Never retry
   without containment.
2. For the Linux build, replace [process group tracking](../../internal/runner/tree_unix.go)
   with a tree bound to that leaf. Count distinct PIDs in `cgroup.procs`.
   Use `populated` in `cgroup.events` to check liveness. Treat unreadable
   population as possibly live. If the count is unavailable or zero while
   possibly live, return one so ordinary exit cannot skip cleanup.
   For SIGTERM, open a pidfd for each member, recheck membership before
   signaling through the descriptor and tolerate a process that already
   exited. For forced termination write `1` to the leaf's `cgroup.kill`.
   Attempt to remove only that directory when closing the tree.

Use a disposable Ubuntu 24.04.5 ARM64 guest (Lima, kernel
6.8.0-147-generic, systemd 255, cgroup v2). Run the controller outside
the service. Launch each agent with `systemd-run` in a unique transient
system service named `q511-*.service`. The prototype rejects other names.
Use `User=<uid>`, `Delegate=yes`, `KillMode=process`,
`Restart=on-failure` and `RestartSec=5s`. Verify the effective account,
main PID, delegation and kill mode. Use private state, a root-owned
executable and configuration, and loopback mutual TLS. These test units
are separate from the [shipped unit](../../deploy/systemd/remote-agent.service).

## Stop and exit matrix

Repeat the [child and trigger matrix](2026-12-linux-process-tree.md#repeating-the-measurement)
under both root and an ordinary account. Run up to six cases concurrently.
For each case use a Python helper that forks immediately. Check that the
runner stays in the service and both parent and child occupy the expected
leaf. Both processes mark SIGTERM. Run once with both continuing after
the signal and once with both exiting on receipt. Use one second of grace
and a three-second deadline for timeout cases.

| Trigger | Cases across both accounts | Result |
| --- | ---: | --- |
| Client stop | 24 | All stopped, 12 forced |
| Deadline | 24 | All timed out, 12 forced |
| Parent exit, default | 12 | Exit 7, one leftover stopped each time |
| Parent exit, keep | 12 | Exit 7, zero stopped, child still writing |

Each row covers inherited group, new group and new session. Stop and
deadline each include both leftover policies. Every child due for cleanup
recorded SIGTERM. For client stops and deadlines only resistant commands
reported `stop.forced: true`. After the final response, check pidfd exit
and compare heartbeat growth over 300 ms.
Require the runner to exit and the leaf to disappear for every cleanup
case. In the unmodified control with delegation, a new-session child
survived a forced client stop without receiving SIGTERM.

## Additional checks outside the matrix

- **Restart with work.** For each account, restart the service while a
  command and its new-session child are running. Verify a new agent PID,
  unchanged runner, parent and child identities, the same live leaf and
  `running` through the API. Start and gracefully stop a second command
  in a separate leaf. The first command continued. Its captured stdout
  contained 18 consecutive numbered lines starting at zero in each run.
  Stopping it through the replacement agent reached both processes and
  escalated after grace.
- **Intentional retention.** Restart after the parent exited and the
  runner left. The retained child continued writing in the same leaf.
  In separate checks with and without a restart, removal as the service
  account returned `EBUSY` while the child lived. Release it, wait for
  `populated 0` and retry. Removal succeeded for both accounts. The
  controller performed this later cleanup. The prototype has no automatic
  collector for retained leaves.
- **Zero grace and failed starts.** Both accounts forced an immediate
  stop with neither SIGTERM marker. A missing executable produced
  `start_failed` and left no leaf. With delegation disabled under the
  ordinary account, directory creation failed with permission denied.
  The accepted process finished as `start_failed` and the requested
  marker file never appeared.
- **Teardown.** Bound each helper's lifetime independently. Release kept
  children and verify exits through pidfds. A separate audit checked all
  90 journals and found no runner log errors. After stopping the services,
  it found no remaining test unit, cgroup, agent, runner or helper.

## Limits

The prototype examined a snapshot of direct members for graceful stop.
It reread the full list for each pidfd. Large trees, concurrent forks
during stop, nested groups and deliberate migration need separate
consideration. No test forced a failed kill or an unreadable population
file. The existing kill wait is bounded and can expire with live work.

The measurement covers one kernel and architecture. It leaves open
desktop and recovery launches, loss of a runner, safe reclamation of
abandoned groups, and policy when placement is unavailable. Ordinary
agent restart must continue to preserve work ([ADR 0040](../adr/0040-unit-file-keeps-runners-alive.md)).
