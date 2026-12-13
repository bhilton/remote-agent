#!/usr/bin/env bash
# Share the event listener so both workflows apply the same check rules.
exec "$(dirname "$0")/../../../.claude/skills/pr-checks/wait-for-checks.sh" "$@"
