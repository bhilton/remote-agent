---
name: slice
description: "Use for a remote-agent feature, defect fix or the next milestone item. Write the contract, delegate implementation, check and simplify the change, review it, and open a pull request."
---

# One slice in Codex

Read and follow `docs/development-workflow.md` from the checkout root.
Use the owner's request for slice selection. The main session owns design,
verification and publication.

- Request an independent read-only design and acceptance review and resolve
  findings before implementation, including when you implement directly.
- When delegating, start the `slice-implementer` subagent defined in
  `.codex/agents/slice-implementer.toml`. Send the absolute working tree
  path and the complete brief from “Implementation brief”.
- After verification, run the global `$simplify` skill on the whole change.
  If unavailable, check reuse, simplicity, efficiency and abstraction
  boundaries yourself. Verify the result before review.
- For independent final review, run `code-review` at `high` without `--fix`
  if available. Otherwise ask a separate independent subagent at high
  reasoning effort to review the final diff read-only against the contract,
  project rules and tests. Include the working tree path and request
  locations and impact for each finding.
- After opening or updating the pull request, use `$pr-checks`
  (`.agents/skills/pr-checks/SKILL.md`) and wait for its result.
