# Recovering a background server after host client loss

2027-01-02 UTC · PROC-2, PROC-5, PROC-11, FILE-1

**Keep application readiness in the framework.** The same running
command could answer a request with `warming`, answer with `ready` or
stop replying. In all 48 abrupt client exits the surviving parent found
and stopped the original server without another launch. A second service
answered fresh requests before and after recovery.

## What the parent retained

Before starting the client worker, the [parent] saved the request ID,
original serving instance and command details. The [worker] submitted
once and normally handed the process ID back through a local file.
It also acted as the TCP client. A successful start established that
the agent had accepted the command. One control exited 23 before
opening a socket.

The [server] published its port after listening. The client sent
a fresh nonce and checked both the echoed nonce and the server's
invocation ID. A different service on the target correctly echoed a
fresh nonce but failed the identity check. The intended server answered
`warming` until the client opened a startup gate. Only the matching
`ready` response established readiness for that exchange.

## Observations

Each case ran three times on each of four platforms. All 12 repetitions
of each case produced the listed result.

| Client path | Parent lookup | Application response after client loss | Server outcome |
| --- | --- | --- | --- |
| Observed early exit | Process ID | No client loss | Exited 23 |
| Requested normal shutdown after readiness | Process ID | No client loss | Exited 0 |
| Died after start reply, before ID handoff | Request scan | Warming | Stopped, exit 0 |
| Died after ID handoff while warming | Process ID | Warming | Stopped, exit 0 |
| Died after a ready response | Process ID | Ready | Stopped, exit 0 |
| Armed a stall after readiness and died | Process ID | Timed out | Stopped, exit 0 |

The last case held the parent's next application request open. The
fixture recorded receipt and kept its listener. A two-second socket
timeout left the agent control path usable. Requiring a successful
application exchange before cleanup would have stranded that server.

## Recovery and isolation

1. The parent inspected the same assigned target again. It checked
   instance and boot identity, platform, version, containment, readiness
   and request index completeness. Each lookup ran in a separate worker
   with an eight-second parent timeout.
2. With a process ID, the helper read the record and compared request ID
   and arguments. It rejected the sibling's ID in every trial. Without
   an ID, it followed all unfiltered pages, two records per page, and
   required a unique request match. A miss or ambiguity must remain
   unresolved under [read-only recovery](../api.md#recover-a-lost-reply).
   Neither authorizes a replacement start.
3. After client loss the parent checked the application and asked the
   sibling to try the same endpoint. It was busy in all 48 cases.
   The parent reread the process by ID and checked the original request
   ID, arguments, working directory, timeout, grace and running state
   before requesting stop. All 48 acknowledgments still said `running`.
   Waiting returned `stopped` with reason `client`, zero exit and no
   recorded escalation.
4. In all 60 trials that opened a listener, the sibling could bind
   and listen on the target's original loopback port after completion.
   It then answered a fresh challenge and exited normally on release.
   Linux also reported confirmed cgroup cleanup. Windows used job
   objects and supplied no cleanup field. A successful rebind establishes
   endpoint availability at that moment, without proving tree cleanup.

## Scope and replay

The [72 observations][data] cover a disposable Ubuntu 24.04 ARM64 VM
with a separate macOS controller and [hosted runs][run] on Ubuntu 24.04
x86-64 and Windows Server 2022 and 2025 with local controllers. See
the [replay instructions][source]. The installed Python client used
mutual TLS with the stock agent. Application challenges used trusted
loopback sockets with automatic forwarding for the VM. The nonce and
invocation ID correlate replies and provide no authentication.

The host client exited abruptly without normal shutdown. The parent,
agent and assignment survived. The missing ID followed a successful
start reply. See the [separate recovery trial](2027-01-read-only-recovery.md)
for agent replacement and incomplete history. No agent deadline stopped
the servers. A 50-second fixture limit bounded abandoned services.
This experiment does not qualify controller restart or Windows 10.

[source]: https://github.com/bhilton/remote-agent/tree/7746d59533007d7b2825f67e8b88df1e79549026/service
[parent]: https://github.com/bhilton/remote-agent/blob/7746d59533007d7b2825f67e8b88df1e79549026/service/probe.py
[worker]: https://github.com/bhilton/remote-agent/blob/7746d59533007d7b2825f67e8b88df1e79549026/service/worker.py
[server]: https://github.com/bhilton/remote-agent/blob/7746d59533007d7b2825f67e8b88df1e79549026/service/server.py
[data]: https://github.com/bhilton/remote-agent/tree/7746d59533007d7b2825f67e8b88df1e79549026/service/data
[run]: https://github.com/bhilton/remote-agent/actions/runs/53235409428
