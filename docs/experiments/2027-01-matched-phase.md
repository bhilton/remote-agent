# Phase cleanup under a script and a standalone executor

2027-01-01 UTC · PROC-2, PROC-5, PROC-6, PROC-11, QA-1

**Both launch forms had the same cleanup outcomes.** A short tool could
leave a usable helper until phase end. After the phase died, delegated
Linux cgroups and assigned Windows jobs cleared the pinned processes.
An explicit Linux process group missed the helper even on success.
Killing the Windows runner before assignment left a suspended process.
The distinction matters when deciding whether to reuse a machine.

This investigation adds a matched control to the
[inner operation trials](2026-12-workload-supervision.md#linux-nested-operations)
and separates controller loss from the deadline in the
[framework trial](2026-12-workload-framework.md#results).
It proposes no change to the API or the
[reference executor](../workload-reference.md). That example requires
each operation to drain. Here the helper intentionally serves the whole phase.

## What the controller saw

We ran each action under both launch forms in each containment mode.
Only a normal finish wrote the phase result file, including a finish
released after HTTP agent replacement. The observer checked the file
through the installed client and locally.

| Action after the tool exited | Public observation |
| --- | --- |
| Release the phase | `exited`, code 0, result `ok` |
| Request stop | Acknowledged with reason `client`, then `stopped` |
| Kill the phase root | `exited`, code 137 on Linux or the injected 89 on Windows |
| Kill and replace only the HTTP agent | New instance on the same boot, same running phase, then normal finish |
| Kill only the runner | `interrupted`, reason `runner_lost` |
| Lose the submitting controller, six-second agent timeout | Still running after controller death, then `timed_out` with stop reason `timeout` |
| Lose the submitting controller, omit timeout | Still running after seven seconds, with runner, root, hold child and responsive helper |

The controller was a separate Python process that submitted the command
and abruptly exited on cue. The observer verified its exit before five
seconds had elapsed from starting the submission, then checked continuity.
The untimed case used a low-level start and was stopped only after recording
survivors. This finite control shows why a phase needs a remote deadline
when its owner can disappear.

## What remained before observer teardown

| Containment | Finished trials | Independent observation | Public cleanup |
| --- | ---: | --- | --- |
| Delegated Linux cgroup | 28 | All pinned processes exited, including after runner loss | All reached `confirmed` |
| Explicit Linux process group | 24 | Helper answered in every case. Runner loss also left the phase and hold child alive | Absent |
| Windows job after assignment | 24 | All pinned processes exited, including after runner loss | Absent |

The first status read still said `running` in all 88 phase trials,
including the 12 untimed controls excluded from the table. All four
pinned processes were still live at that sample in every client-stop
case. After a normal finish the process-group trials reported zero
leftover children stopped while the escaped helper still answered.

Of 24 ordinary finished cgroup trials, 13 first showed `confirmed` and
11 first showed `unconfirmed`. All four delayed controls first showed
`unconfirmed`. Count the earliest recorded finished response, including
a diagnostic read before the polling loop. These counts depend on timing.

### While Linux recovery was pending

In three ordinary runner-loss cases readiness was false but a fresh
probe already ran at admission. To hold the window open, four additional
runner-loss trials used three seconds of grace and a helper ignoring
SIGTERM. All four refused a fresh start with HTTP 503
`cleanup_unconfirmed`. Inspection, same-ID status, reading captured
stdout (empty) and challenging the sibling still worked while readiness
remained false. After confirmation and restored readiness a new probe
ran in each trial. See the [admission tests](2026-12-linux-cgroup-admission.md)
for retained replay and refusal of unsafe deletion.

### Windows before job assignment

A separate disposable build paused between suspended creation and job
assignment. The observer pinned the child and runner without holding a
job handle. Each Windows image ran both forms through both paths.

- Passing an invalid job handle to the real assignment call exercised
  normal error handling. All four starts ended `start_failed` and the
  child was gone.
- Killing the runner at the gate gave four `interrupted` records with
  `runner_lost`. The suspended child was still alive one second after
  settlement and runner exit in all four. The observer recorded it before
  terminating it through the pinned handle.

The first read still said `accepted` in all eight cases. Neither path
published a PID or start time or ran the tool. Cleanup readiness was true
even with the suspended child present. This reproduces
the [assignment gap](2027-01-atomic-windows-job.md#runner-verification) under injection. It
does not measure how often a crash lands in that window.

## Framework guidance

1. Judge the phase from its outcome and required result. A confirmed drain
   cannot recover a missing result. Treat loss of the HTTP agent separately
   from loss of the runner. Reconcile the original command before retrying.
2. Give both forms an outer timeout. Keep individual tool deadlines and
   phase-scoped helper lifetimes with the workload. Use delegated cgroups
   for Linux helpers that can change sessions.
3. Recheck pending cleanup within a bounded recovery budget. Withhold reuse
   for known survivors or unresolved cleanup. If proof is required and the
   API cannot supply it, require independent containment evidence or recycle
   the allocation. In particular, an interrupted Windows start with no PID
   can still have a live child. Assess device health separately even after
   every observed process exits.

## Reproduction and limits

The [matrix run][run] used the [archived workflow][workflow] and the
verified [v0.1.61 release][release] agent and Python wheel with Python 3.14
over loopback mutual TLS. Only the eight [gated starts][gate] used an
instrumented agent. Hosted targets were Ubuntu 24.04 x86-64 and ARM64,
`windows-2022` and `windows-latest`. These observations do not qualify
Windows 10, Kubernetes, hardware health or arbitrary unobserved descendants.

- Use fresh state per case. Submit a script via `script` or a Go executor via `argv`.
  Both run the [same tool][phase] and then wait on a direct hold child.
  Verify the helper's new session on Linux or its membership in a nested
  Windows job without inner kill-on-close. Leave the outer leftover policy
  at its default stop, with zero grace except in the delayed control.
- [Pin the processes][observer] using pidfds or Windows process handles.
  Check parentage, wait for tool exit and demand a fresh helper response
  before injection. Challenge a separately submitted sibling before and
  after each fault. During HTTP downtime challenge both processes again.
  All sibling controls passed, including the gated starts.
- Read the same process ID and check request ID, PID and start time.
  Poll for finish for up to 12 seconds, then recheck pending cleanup for
  up to five seconds. After diagnostics and a further 600 ms, sample the
  pinned survivors and challenge any surviving helper. Record evidence
  before stopping controls or killing survivors. Verify their exits.
  The Linux delegated service and Windows watchdog bound the suite to
  360 seconds per host.
- The run artifacts contain `revision.txt`, `rows.jsonl` and, on Windows,
  `gate.json`. Count only the complete matrix. The [pilot][pilot] lacked
  the delayed control. An [incomplete run][partial] misidentified the
  runner handle in that control and was excluded.

[run]: https://github.com/bhilton/remote-agent/actions/runs/53097842030
[pilot]: https://github.com/bhilton/remote-agent/actions/runs/53097399573
[partial]: https://github.com/bhilton/remote-agent/actions/runs/53097646621
[release]: https://github.com/bhilton/remote-agent/releases/tag/v0.1.61
[workflow]: https://github.com/bhilton/remote-agent/blob/1570b159980426801f76d527dcadde26bdad7fa8/.github/workflows/matched.yml
[observer]: https://github.com/bhilton/remote-agent/blob/1570b159980426801f76d527dcadde26bdad7fa8/matched.py
[phase]: https://github.com/bhilton/remote-agent/tree/1570b159980426801f76d527dcadde26bdad7fa8/phase
[gate]: https://github.com/bhilton/remote-agent/blob/1570b159980426801f76d527dcadde26bdad7fa8/make_gate.py
