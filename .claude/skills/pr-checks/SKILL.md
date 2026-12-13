---
name: pr-checks
description: "Wait for the checks of a pull request without polling, and report when all of them have finished. Use right after opening a pull request or pushing to one, and whenever asked to say when CI is done. Runs a script in the background that listens for events from GitHub; the session is called again when it exits. Never merges."
argument-hint: "[pull request URL or number]"
---

# Wait for the checks of a pull request

A session that opens a pull request has no way to learn that its checks have
finished, short of being asked again. The owner then has to come back and
look. This skill closes that gap: a script waits for the checks and exits
when none is pending, and the session reports what it found.

The script does not poll. It listens with `gh event listen`, which delivers
an event when a check suite completes, and reads the checks after each one.

The pull request: $ARGUMENTS

When the line above is empty, it is the pull request of the current branch.

## 1. Start the wait

Run the script as a background command (the Bash tool with
`run_in_background`), from the root of the working tree:

```
.claude/skills/pr-checks/wait-for-checks.sh <URL or number>
```

It has to run in the background. A background command calls the session
again when it exits, and that call is the notification. In the foreground it
would hold the session for as long as the checks run and be cut off by the
time limit of a command.

Then go on with other work, or end the turn. Do not read the output while it
runs, do not sleep, and do not start a second way of watching the checks.

The moment it is started does not matter. It reads the checks itself once it
is listening, so it is correct right after `gh pr create`, in the middle of
a run, and after the checks have finished, when it returns at once.

`--timeout` takes seconds or a duration such as `45m`. The default is 30
minutes, several times what CI in this repository takes. Give more only for
a pull request that starts a slower workflow.

## 2. When it exits

The last lines of its output are the result, and the exit status says which
kind it is:

| Status | Meaning | What to do |
| --- | --- | --- |
| 0 | Every check passed. | Tell the owner. If nothing is left unverified, ask whether to merge. |
| 1 | At least one check did not pass. The output names them. | Read why (`gh run view --log-failed`, or the check's page), and tell the owner what failed and why. If the cause is in the change, fix it and push, then start the wait again. |
| 2 | Timed out while a check was pending, or before any was reported. | Tell the owner which checks were pending. Start the wait again if they are still running. If none was reported, find out why no workflow started. |
| 3 | The pull request was merged or closed. | Say so. There is nothing to wait for. |
| 4 | The wait itself failed. The error from `gh` is in the output. | Read it. Fix what it names, or tell the owner. |

A passing result is a reason to ask and never a reason to merge. This skill
does not merge, and it does not enable auto-merge: the owner is asked before
every merge, and auto-merge would take that answer away.

A cancelled check counts as one that did not pass. It did not show that the
commit is good, and reporting it as passed would be a claim nobody checked.

## What the script takes care of

These are the reasons it is a script and not one `gh` command. Keep them when
changing it.

- **It reads after it listens.** Events from before the listener attached
  are not delivered later. The first read of the checks therefore comes
  after the listener reports that it is attached. Reading first would leave
  a gap in which the last check could finish unseen.
- **It reads after every event.** Each check suite sends its own event, so
  one event does not mean the checks are done. A completion event can
  arrive before the checks or workflow runs show completion. If the
  immediate read still leaves the wait open, the script checks once more
  after one second. It then waits for another event without polling.
  Diagnostics on stderr show UTC times, event types and pending counts.
  A confirmation can still find stale data. With no further events the
  timeout read is the last opportunity to recover.
- **No check is not the same as no pending check.** For a moment after a
  pull request is opened, and after each push, the head commit has no check
  at all. The script keeps waiting then. It also asks whether a workflow
  run of the head commit is unfinished before it reports, because a job
  that waits for another job has no check until it starts.
- **A push starts it over.** A new head commit has new checks. The script
  starts a new listener for it, with the whole timeout again, and reports on
  the new head only.
- **A merge or a close ends it.**
- **A timeout is checked.** Events are lost while the stream to GitHub is
  disconnected. The listener reports when it attaches again, which leads to
  a read, and after a timeout the script reads the checks once more. So a
  result that was missed is reported late and not as a timeout.

## Limits

- **github.com only.** GitHub does not offer these events for GitHub
  Enterprise Server or for GHE.com. The script fails there with status 4.
- **`gh` needs the `event listen` command.** The script was written against
  gh 2.107.0.
- **A subscription lasts 24 hours.** The listener works through a
  subscription on the account, which expires after 24 hours, and an account
  has a limited number of them. A wait cannot be longer than that, whatever
  `--timeout` says.
- **The session has to be running.** The report arrives because the
  background command calls the session again. If the session or the
  application is closed before the script exits, nobody is told. Read the
  checks by hand afterwards: `gh pr checks <URL or number>`.
- **It reports every check,** required or not. A check that is allowed to
  fail still gives status 1; say so to the owner instead of treating it as
  a pass.
- **A lost connection can delay the report.** Nothing arrives while the
  stream is disconnected. The result is then found when the listener
  attaches again, or at the timeout at the latest.
