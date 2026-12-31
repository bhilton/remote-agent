# A restarted agent can inherit the PID in a stale listen file

On Windows Server 2022 the [deadline test](https://github.com/bhilton/remote-agent/actions/runs/51064394285/job/157668634183)
observed the command's stop marker while the agent was down (PROC-6,
REL-4). When the agent restarted, it logged port 54749. The harness
tried port 54723 for 30 seconds. The original job did not log the first
PID or the selected record, so it cannot directly establish PID reuse.

## Reproduction

Use the agent and acceptance harness at `33389b7` on hosted Windows
Server 2022. Run six parallel lanes. Within each lane, repeatedly launch
the agent in developer mode on loopback port zero, call the harness's
`waitForListenFile`, kill the agent and wait for exit. Record the file
before each restart. Leave the file untouched. No tracked command or
deadline is needed.

With one state directory per lane, [12,000 launches](https://github.com/bhilton/remote-agent/actions/runs/51066890788)
produced no stale selection. To vary the interval between uses of a
directory, [cycle through independent directories](https://github.com/bhilton/remote-agent/actions/runs/51067628948)
within each lane. Stop launching on the first stale selection per job.
Read the replacement record independently, query both addresses, then
call the harness's unchanged `connect` with the record it selected.

| Directories per lane | Time since kill | Reused PID | Selected port | New port | Attempts on old port |
| --- | ---: | ---: | ---: | ---: | ---: |
| 16 | 0.675 s | 5364 | 53813 | 53898 | 1,452 |
| 48 | 4.485 s | 6356 | 58138 | 58430 | 1,442 |
| 96 | 9.061 s | 616 | 57490 | 58101 | 1,442 |

Each selection matched the previous file in all three fields. The
replacement published a different address and start time. Its
`GET /v1/agent` returned that new start time. The old port refused
connections and each job reproduced the 30-second timeout.

## Cause at `33389b7`

[ADR 0022](../adr/0022-acceptance-harness.md) allows the file to outlive
the agent. Atomic replacement lets a reader see the complete preceding
record until publication. In [the harness](../../acceptance/harness_test.go),
`waitForListenFile` accepted that record when the operating system reused
its PID. Then `connect` built a client once and `waitForAPI` retried
the selected URL without consulting the file again. A longer timeout
would keep trying the same port.

Both HTTP and mutual TLS restarts shared this code. Two other checks
assumed that a replacement must get a different PID, even if the file
was fresh. They were [the log sequence test](../../acceptance/state_test.go)
and [the Linux systemd fixture](../../acceptance/systemd_fixture_linux_test.go).
The Windows experiment did not exercise those checks.

## Verification

[Repeat on Windows Server 2022](https://github.com/bhilton/remote-agent/actions/runs/51069199633)
using the full startup helper at `c4203e0`. Each job required the system
to assign the previous PID to a replacement using the same directory.
All three selected the new port and verified the new start time against
the API.

| Directories per lane | Reused PID | Previous port | Selected port |
| --- | ---: | ---: | ---: |
| 16 | 3404 | 61388 | 61592 |
| 48 | 4796 | 50023 | 50587 |
| 96 | 7384 | 56711 | 57880 |

Under [ADR 0022](../adr/0022-acceptance-harness.md#starting-agents),
the harness reads the previous record before launch. It waits for the
launched PID and a change in PID, address or start time, then checks
`started_at` against the first successful API response. If all fields
repeat, it times out.

[TestListenFileWithReusedPID](../../acceptance/listen_check_test.go)
holds the stale record through the first poll, then publishes a wrong
PID before the replacement. This reproduces the selection problem
without depending on PID allocation.

On Ubuntu ARM64, the shipped systemd unit passed restart, stop followed
by start, and automatic recovery after killing the main process.
