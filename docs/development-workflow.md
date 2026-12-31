# Development workflow

Use this guide for one topic in one pull request. The designing session
owns the contract, verification, commits and PR. Follow the
[project rules](../AGENTS.md#how-we-work) and use the native skills
listed there for tool-specific commands.

## Choose the work

Start with the owner's request. For “what's next?”, follow **Next** in
the [plan](plan.md)'s **Built** summary, then the first unfinished,
actionable item in plan order. Respect holds and prerequisites. An open
“Decide first”, “Spike first” or “Prototype first” takes its own slice
before dependent work. Record experiments in [experiments/](experiments/).
Report a reproduced problem before choosing a fix.

Check the plan against the code and correct stale progress. Explain the
choice briefly. If the order is clear, proceed. If a defect should go
first or an item needs splitting, recommend an independently testable
piece, explain the alternative and wait for the owner's choice.

Check the working tree before editing. Use a topic branch off main.
Leave unrelated changes alone. Include progress, remaining work and the
next step in the plan for milestone work. Update affected conventions
in the same PR.

## Design and acceptance

Read the affected code, [requirements](design.md), ADRs and project
rules. Identify the requirement IDs or [API contract](../api/openapi.yaml)
and define success. Ask the owner about unresolved choices one at a time.
Give a recommendation and reasons. Wait for each answer and carry forward
decisions already made.

**Documentation only.** Check claims against the implementation, try
relevant examples and verify links and headings from each entry point.
Skip code implementation, simplification and code review. Review the
whole change and continue to [PR checks](#pull-request-checks).

**Every code change, including mechanical work.** Write the applicable
contract and acceptance case first. Run it against the baseline and
confirm the expected failure. Investigate an unexpected pass or failure.
For a defect, explain why existing tests missed it and add regression
coverage. Explain any case where a test is impractical.

Before implementation or handoff, ask an independent agent to review
the requirements, proposed contract and acceptance criteria read-only.
Ask about failure modes, missing tests and simpler alternatives. Resolve
findings, settle new choices with the owner and update the contract and
tests. If the slice involves a design decision, delegate implementation
using the brief below, even when the code is straightforward. Implement
changes with no design question directly.

## Implementation brief

Send the native `slice-implementer` the absolute working tree path and
these seven fields. Assume it has no conversation history.

| Field | Include |
| --- | --- |
| Goal | Expected result, requirement IDs and applicable ADR or question |
| Read first | Files and documents that establish the design |
| In scope | Files and packages to change |
| Do not touch | The designing session's contract (ADRs, design, OpenAPI, client signatures and failing acceptance case) and excluded work, with reasons |
| Constraints | Settled choices, applicable project rules and why obvious alternatives were ruled out |
| Tests required | Additional cases, including edge conditions and regressions |
| Done when | Observable acceptance result and exact checks to run |

Leave the tree to the implementer while it works. The implementer writes
and tests only the assigned changes, leaves them uncommitted and reports
results. It stops on a conflict or missing decision. The designing session
resolves the issue, corrects the contract and returns the revised brief
to the same agent. Never weaken a test to fit the implementation.

## Verification

Throughout verification, including simplification and review, correct
small issues directly. Send larger fixes to the same implementer for
delegated work.

1. Read the whole diff including new files against the contract, brief
   and project rules. Run the checks yourself. Confirm new regression
   tests fail for the intended reason without the fix, using a separate
   clean copy if needed.
2. Follow the [development commands](../README.md#development).
   Use `make check` during development and `make all` before a code PR,
   including local macOS tests, race detection and installed-wheel
   integration. Run uv projects serially. See the same guide for native
   Windows commands. For platform changes also cross-build and check
   `go fix` for affected targets, including Linux and Windows for tagged
   files. For example, run
   `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...` to cross-build
   for Windows. Use `go test ./acceptance/...` for focused acceptance work.
   Test release and installation tooling separately with
   `make check-release` in a clean checkout of the change.
3. After checks pass, simplify the whole change once using the native
   skill. Preserve intentional constraints and explain non-obvious ones
   in code. Cover any defect found and rerun checks after edits.
4. Obtain a separate independent read-only correctness review of the
   final diff against the contract, tests and rules. Ask for locations
   and impact. Assess each finding. After **any** review fix, add
   regression coverage where applicable, rerun checks and obtain a final
   independent review without another simplification pass. If that review
   finds more defects, stop and report them before opening or updating
   the PR.

Report cleanup decisions, review findings, reasons for rejecting or
deferring suggestions and anything left unverified.

## Pull request checks

Describe what changed and why in the PR. Omit authorship commentary.
As soon as you open or push to a PR, start one background wait with the
native `pr-checks` skill. Follow it through completion and report the
result. Reuse a running wait for that PR. A status request alone
authorizes only observation and reporting.

The [listener](../.claude/skills/pr-checks/wait-for-checks.sh) requires
`gh event listen` on github.com. It subscribes before reading to avoid
missing a completion. Each event triggers a read. A suite event can
precede updated results, so an inconclusive read gets one confirmation
a second later. A workflow can still create jobs after visible checks
finish. A changed head starts a fresh wait. Reconnection and timeout
trigger another read in case events were lost. Do not poll.

The default is 30 minutes per head. Pass e.g. `--timeout 45m` before
the PR argument to change it. Account subscriptions are limited and
expire after 24 hours. Restart the listener if the session ended.

| Exit | Meaning and action |
| --- | --- |
| 0 | At least one check reported, none pending or failed and no unfinished workflow. Neutral and skipped runs count as passing here. Verify the required `check` job itself succeeded on the reviewed head before recommending merge. |
| 1 | A check failed or was cancelled, even if optional. Inspect the failure, e.g. `gh run view <run> --log-failed`. Report unrelated failures. For authorized fixes follow verification again, push and wait again. |
| 2 | No checks, pending checks or an unfinished workflow at timeout. If no run started, investigate the trigger and report the cause or blocker. Otherwise inspect the run and restart the wait if still active. |
| 3 | PR closed or merged. Report which. |
| 4 | Wait failed. Diagnose the reported error, restart when resolved or report the blocker. |

Report skipped coverage accurately. Ask whether to merge only when the
reviewed head passed and verification is complete. Never enable auto-merge.

## Merge and publication

1. With explicit owner approval for this head, preserve any
   [release marker](release.md#publish-from-main) in the squash subject.
   Run `gh pr merge <number> --squash --match-head-commit <sha>`.
   Even after an error, check
   `gh pr view <number> --json state,mergeCommit,headRefOid` before
   retrying or cleaning up. Confirm `MERGED` and the approved head.
2. Locate the main checkout with `git worktree list`. Never switch
   branches or commit in another checkout. If working in the primary
   checkout on your clean slice branch, switch back to main when free.
   Only on clean main run `git -C <main> pull --ff-only origin main`.
3. Remove only this slice's worktree and branches. Require empty
   `git status --porcelain` in the slice checkout and verify branch
   tips against the merged PR head before removal. Delete the remote
   branch only if still at that SHA. From the main checkout, unlock
   only a lock you placed, then use `git worktree remove <path>` for a
   slice worktree and `git branch -D <branch>` for the verified local
   tip. Squashing leaves the original commits outside main's history.
   Finish work in the slice directory before removing it.
4. Report the merge commit, local main revision and cleanup. If a safety
   check fails, leave affected resources alone and explain the remaining
   steps with commands. PR checks cannot establish publication. When
   requested, verify push CI for the merge commit and separately
   [check the release](release.md#publish-from-main), including the tag
   and all six files against the qualified candidate. Otherwise say what
   remains unverified.
