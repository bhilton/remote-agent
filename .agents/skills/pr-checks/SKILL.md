---
name: pr-checks
description: "Wait for GitHub pull request checks after opening or updating a PR, or when asked to report CI status. Use the event listener and report the result without merging."
---

# Wait for checks in Codex

Read and follow “Pull request checks” in `docs/development-workflow.md`
from the checkout root, including for a standalone status request.

From that root, run the listener with the requested URL or number.
Omit the argument for the current branch.

```sh
.agents/skills/pr-checks/wait-for-checks.sh <URL or number>
```

Start with a short `exec_command` yield interval. If it returns a session
ID, keep it and continue independent work. Use `write_stdin` with empty
input and that same ID until the command exits. Apply the shared exit
instructions and report the result before ending the turn.
