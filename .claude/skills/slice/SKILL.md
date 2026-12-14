---
name: slice
description: "The working flow for one slice of remote-agent. Design in the main session, implementation by an Opus subagent from a written brief, then /simplify, then /code-review, then commit and pull request. Use when asked to build a feature, fix a defect or take the next piece of a milestone in this repository. Not for questions, reviews of existing code or changes to documents only."
argument-hint: "[what to build or fix]"
---

# One slice of work

A slice is one topic that ends in one pull request: a defect, a piece of a
milestone, or a settled question turned into code.

The owner's split is that the Fable model designs and the Opus model
implements. The session that runs this skill is the designing session. It
decides, writes the contract, judges the result and lands it. A subagent
pinned to Opus writes the code in between. Every slice with code in it then
ends with `/simplify` and `/code-review`, in that order.

The slice: $ARGUMENTS

## Which slice

When the line above names the work, that is the slice. When it does not
("the next slice", or nothing), `docs/plan.md` decides: it lists the
milestones in build order, and its `Built:` paragraph says how far the work
has come.

1. Take the first milestone that the `Built:` paragraph does not list as
   complete.
2. In that milestone, an item marked "Decide first", "Spike first" or
   "Prototype first" that is still open comes before everything else, and is
   a slice of its own. A decision ends in an ADR, a spike or a prototype in
   `docs/experiments/`. The plan puts them first because the items after
   them are built on the answer.
3. Otherwise take the first item, from the top, that the `Built:` paragraph
   does not list. If the paragraph and the code disagree about what exists,
   the code is right: say so, and correct the paragraph in this slice.
4. An item is often more than one pull request. Cut it so that the first
   slice can be tested on its own and nothing later has to undo it.

Then tell the owner which slice you took and why, in a line or two.

- If the plan left no choice, go on to step 0 without waiting. The owner can
  stop you, and step 1 asks before anything is decided.
- If you had to choose (how to cut an item, or two items the plan does not
  order), give your choice, the alternative and the reasons, and wait for
  the answer.
- If something looks as if it should go ahead of the plan (a confirmed
  defect that is open, a check that fails on `main`), say so and ask. Do
  not reorder the plan on your own, and do not pass over the problem
  either.

## 0. Which parts apply

- If you are not running on Fable, say so to the owner before you start. The
  split assumes the designing session is the stronger model.
- A slice with a design decision in it takes every step below.
- A slice with no design question (the shape of the fix is plain from the
  code, or the change is mechanical) skips steps 2 and 3: write the code
  yourself. A brief costs more than it saves when there is nothing to decide.
  Steps 4 to 7 still apply.
- A change with no code in it (documents only) skips steps 5 and 6. Both
  skills look at code.

## 1. Design

Work on a branch, not on `main`.

1. Read the code and the documents the slice touches before proposing
   anything: `docs/design.md`, the ADRs it names, `docs/plan.md`, and the
   rules in `CLAUDE.md` for the packages involved.
2. Name the requirement IDs in `docs/design.md`, or the promised contract,
   that the slice serves. A slice that serves none is not built: it is a
   question for the owner first, whether a requirement changes (`CLAUDE.md`,
   "How we work").
3. Put each open decision to the owner, one per message, with the context, a
   recommendation and the reasons. Wait for the answer. Do not hand over a
   brief that rests on a decision the owner has not made.
4. Write the decision into the repository yourself: the ADR, the matching
   part of `docs/design.md`, `api/openapi.yaml`, and the signature of any new
   call in `client/`. These are the contract, and the contract is design
   work.
5. Write the acceptance case that shows the slice is done, run it, and see it
   fail for the reason you expect. A case that fails for another reason, or
   passes, means the design or the case is wrong. For a defect, this is the
   test that the existing tests lacked.
6. Before writing implementation code or sending a brief, ask an independent
   agent for a read-only design review. Include the requirements, proposed
   contract and acceptance criteria. Ask where the design could fail, what
   the tests miss and whether a simpler design meets the requirements.
   Wait for the review. Resolve findings, put any new decisions to the
   owner one at a time, and update the contract and tests before proceeding.
   This applies even when steps 2 and 3 are skipped. Step 6 still reviews
   the final code.

## 2. The brief

The implementer starts with no knowledge of this conversation. The brief is
all it has, so it must stand alone. Write it in this form:

```
Goal: one or two sentences, the requirement IDs it serves, and the ADR or
  question it implements.
Read first: the files and documents that hold the design.
In scope: the files and packages to change.
Do not touch: what stays as it is, and why (the contract files from step 1,
  and anything nearby that looks wrong but belongs to another slice).
Constraints: the design decisions that bind the code, and the rules from
  CLAUDE.md that apply to these packages.
Tests required: the cases that must exist, beyond the acceptance case that
  already fails. Name the edge cases.
Done when: the acceptance case passes and the checks in CLAUDE.md are clean.
```

State what you ruled out and why, when the obvious approach is one of them.
Otherwise the implementer is likely to take it.

## 3. Implementation

Start the `slice-implementer` agent with the brief. Its definition
(`.claude/agents/slice-implementer.md`) pins the model and holds the rules
that are the same for every slice, so the brief carries only what is specific
to this one.

The agent works in this working tree. Do not edit files in it while the agent
runs.

If the agent stops and reports that the brief is wrong, it is doing what it
was told. Settle the design question (with the owner, if it is theirs), fix
the contract files, and send the corrected brief to the same agent so that
it keeps what it has learned. Do not tell it to work around the problem.

## 4. Check the result yourself

The agent's report says what it meant to do. Only the diff and the checks say
what it did.

1. Read the whole diff, against the brief and against the rules in
   `CLAUDE.md`.
2. Run every check in "Stack, build and test" of `CLAUDE.md` yourself,
   including the ones behind build tags when such files changed.
3. Confirm that the new tests fail without the change. For a fix, take the
   fix out and watch the test fail. A test that passes either way protects
   nothing.

Send what is wrong back to the same agent. Fix a few lines yourself.

## 5. /simplify

Run the `simplify` skill on the change.

It comes before the review because it edits code. A review is a statement
about the code it read. Anything changed afterwards has not been reviewed.

Much of the complexity in this codebase is there on purpose, and `CLAUDE.md`
records where: the comparison joined to the read in `follow`, the lock as the
only test of a live runner, and others.
Refuse a simplification that undoes one of these, and add the comment that
would have stopped the suggestion if it is missing.

A cleanup that restructures more than a few lines goes to the implementer
agent. Run the checks of step 4 again afterwards.

## 6. /code-review

Run the `code-review` skill at level `high` on the change, without `--fix`.
Use `max` or `ultra` only when the owner asks for it.

Findings at this level include uncertain ones, so each one gets a decision
from you, not an automatic fix:

- Real: fix it. A defect gets a test that fails without the fix, the same as
  any other defect in this project. Fixes beyond a few lines go to the
  implementer agent.
- Not real, or out of scope: record why. The owner sees the list in step 7.

Run the checks again after the fixes. If the fixes went beyond a few lines,
review once more. After that second pass, stop: report what is still open to
the owner instead of going round again. Do not run `/simplify` a second
time.

## 7. Land it

1. Commit and open the pull request. The description states what changed and
   why, with no text about how or by whom it was written. Then start the
   wait for its checks in the background, as the `pr-checks` skill
   (`.claude/skills/pr-checks/SKILL.md`) describes, and go on with the items
   below while they run. Without it the session never learns that the checks
   have finished, and the owner has to come back and look.
2. If the slice built an item of a milestone, or part of one, the `Built:`
   paragraph of `docs/plan.md` says so in the same pull request, down to the
   item and to what is left of it. The next slice is found from that
   paragraph, so a slice that leaves it stale makes the next one start in
   the wrong place. When the item was the last of its milestone, the status
   paragraph of `CLAUDE.md` changes too.
3. If the slice settled a convention, the `CLAUDE.md` update is part of the
   same pull request.
4. Tell the owner, in the closing message: what the review found, which
   findings were rejected and why, and anything that was not verified.
5. When the wait ends, tell the owner the result. If a check failed because
   of the change, fix it, push and start the wait again. When every check
   passed and nothing is left unverified, ask the owner whether to merge. Do
   not merge without that answer, and do not enable auto-merge.
6. On the owner's yes, finish the slice in this order. A slice that stops at
   the merge leaves a local `main` without the change, and a worktree and a
   branch that nobody removes; the next session then starts from a stale
   checkout and the owner cleans up by hand.
   1. Merge by squashing and delete the branch on GitHub:
      `gh pr merge <number> --squash --delete-branch`. Then confirm with
      `gh pr view <number> --json state,mergeCommit` that the state is
      `MERGED`. In a worktree `gh` can report that it could not switch to
      `main` or delete the local branch. The merge has happened all the
      same, and the next two items do what `gh` could not.
   2. Bring `main` up to date in the main checkout, which is the first
      entry of `git worktree list`:
      `git -C <main checkout> pull --ff-only origin main`. Do it only when
      that checkout is on `main` and `git -C <main checkout> status` shows
      no changes; otherwise leave it and tell the owner. A session that
      works in a worktree runs this one command in the main checkout too.
      It never switches the branch of the main checkout and never commits
      there: other sessions share it.
   3. Remove what the slice made for itself: its worktree, if it has one,
      and its local branch. First check that `git status --porcelain` in
      the worktree prints nothing, and that the head of the branch is the
      head of the merged pull request
      (`gh pr view <number> --json headRefOid`). Then, from the main
      checkout, `git worktree remove <path>` (after `git worktree unlock
      <path>` if this session locked it) and `git branch -D <branch>`. It
      has to be `-D`: after a squash the branch is not merged as git sees
      it, and the check of the head is what makes the removal safe. If
      either check fails, remove nothing and say why. Leave the worktrees
      and branches of other sessions alone.
   4. Tell the owner what is true now: the merge commit, where the local
      `main` is, and what was removed. Name anything that could not be
      done, with the command that does it.

   Removing the worktree comes last, because the session's working
   directory goes with it.
