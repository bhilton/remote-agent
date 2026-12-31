---
name: slice
description: "Use when asked to build a feature, fix a defect or take the next piece of a milestone in remote-agent. Excludes questions, reviews of existing code and changes to documents only."
argument-hint: "[what to build or fix]"
---

# One slice in Claude Code

The owner expects Fable to design and Opus to implement delegated work.
If you are not running on Fable, tell the owner before you start.

Read and follow `docs/development-workflow.md` from the checkout root.
Use $ARGUMENTS for slice selection. The main session owns design,
verification and publication.

- Request an independent read-only design and acceptance review and resolve
  findings before implementation, including when you implement directly.
- When delegating, start the `slice-implementer` agent pinned to Opus in
  `.claude/agents/slice-implementer.md`. Send the working tree path and
  the complete brief from “Implementation brief”.
- After verification, run `/simplify` on the whole change and verify the
  result. For independent final review, run `/code-review` at `high`
  without `--fix`. Use `max` or `ultra` only at the owner's request.
- After opening or updating the pull request, use `/pr-checks`
  (`.claude/skills/pr-checks/SKILL.md`) and handle its completion notification.
