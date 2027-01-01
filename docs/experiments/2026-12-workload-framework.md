# Prepared workload framework trials

## Question

Can one controller use the installed Python client to run the same
[workload](../../examples/workload/reference/README.md) as a standalone
caller, recover lost submissions and withhold run after a failed prepare?
Can the agent bound descendants after controller loss (PROC-2, PROC-5,
PROC-6, PROC-11, LOG-2, FILE-1, QA-1)?

## Setup

The [first matrix](https://github.com/bhilton/remote-agent/actions/runs/53073607395)
passed on Ubuntu 24.04 x86-64 and ARM64, windows-2022 and windows-latest.
The [expanded matrix](https://github.com/bhilton/remote-agent/actions/runs/53074042450)
added parent traversal. The [evidence trials](https://github.com/bhilton/remote-agent/actions/runs/53074425672)
use the [archived workflow](https://github.com/bhilton/remote-agent/blob/0d42f89f9fa06a7f4136fcadae5b6312a6d2da8f/.github/workflows/framework.yml)
and [observer](https://github.com/bhilton/remote-agent/blob/0d42f89f9fa06a7f4136fcadae5b6312a6d2da8f/examples/workload/probe.py).
Keep fault injection separate from normal CI. Build the executor once,
package the plugin, SDK and dependency with uv 0.14.0 and Python 3.14.10
and serve the pinned artifacts on loopback.

Run TestPreparedOperations in a bounded delegated service with private
networking on Linux or a kill-on-close job on Windows. Close the origin
between prepare and run. The standalone test also passed in a Linux
ARM64 VM with only loopback connectivity for the service.

Run TestFrameworkProbe against the acceptance suite's mutual TLS agent
using a fresh wheel installation. Each trial gets its own workspace.
Read reports through the client. Inspect local PID markers only in the
independent observer. Check original pidfds or process handles for exit.

## Results

| Injection | Observed result |
| --- | --- |
| Close each submitting client after acceptance and raise a transport error | The driver found the two distinct requests, one command per ID. Both passed. |
| Hold a wrapper open after real prepare succeeds and kill the wrapper | The ready file matched. The command failed and the driver withheld run. |
| Stop run while A and B and their children are active | The agent reported a client stop. All pinned processes exited. |
| Exit the controller process immediately after run submission | The agent reported a timeout. All pinned processes exited without a controller stop. |

The death trial shortened the agent timeout to two seconds while
keeping the executor limit at 60 seconds. This distinguishes the agent
deadline from ordinary completion of the three-second tool. The wrapper
makes the interval after publication deterministic. It tests the outer
command decision, without timing a kill against the executor's rename.
The transport fault discards a real accepted response in the client.
Portable tests separately cover absent and duplicate matches.

The expanded matrix passed on all four runners. In each stop and
controller-loss trial the observer pinned run, the plugin, both exec
supervisors, both tools and both children. Following the parent chain
also covered five intermediate processes on Windows. All eight Linux
handles and all thirteen Windows handles signaled exit in each trial.

Linux reported confirmed cleanup. Windows omitted the agent cleanup
field. After a stop the driver left Windows cleanup unknown even when
the independent observer saw every pinned process exit. Withdraw the
assignment when evidence is insufficient. Neither these observations
nor successful cleanup qualify hardware health, Windows 10 or a
Kubernetes deployment.

The final evidence trials passed on all four runners. After a successful
attempt the observer added a child B stop marker and collected evidence
again. The verdict was failed with complete evidence. In a separate
reread it removed that marker, changed A's report to early zero exit
and removed C's report. The verdict remained failed with incomplete
evidence. These injections exercise interpretation of files after exit.
