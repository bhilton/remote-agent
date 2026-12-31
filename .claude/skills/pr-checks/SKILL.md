---
name: pr-checks
description: "Wait for GitHub pull request checks without polling. Use after opening a pull request or pushing to one, and whenever asked to report CI status. Report on background completion. Never merge."
argument-hint: "[pull request URL or number]"
---

# Wait for checks in Claude Code

Read and follow “Pull request checks” in `docs/development-workflow.md`
from the checkout root, including for a standalone status request.

From that root, use the Bash tool with `run_in_background` set to true.
Supply the URL or number from $ARGUMENTS. Omit the argument for the
current branch.

```sh
.claude/skills/pr-checks/wait-for-checks.sh <URL or number>
```

Continue independent work or end the turn. Leave the session open so the
background command can notify it on exit. Do not sleep or read the output
while it runs. On notification, read the result, apply the shared exit
instructions and report it to the owner.
