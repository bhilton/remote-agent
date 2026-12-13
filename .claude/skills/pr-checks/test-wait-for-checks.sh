#!/usr/bin/env bash
# Exercise the shared listener through its wrapper, without a network or clock.
# Run from the repository root with bash .claude/skills/pr-checks/test-wait-for-checks.sh.
set -eu

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export PATH="$work:$PATH" work

# Only a one-second confirmation advances the simulated GitHub snapshot.
cat > "$work/sleep" <<'SH'
#!/bin/sh
echo "sleep $*" >> "$work/trace"
touch "$work/confirmed"
SH

cat > "$work/gh" <<'SH'
#!/bin/sh
case "$1 $2" in
  'event listen')
    if [ "$scenario" = push ]; then echo listen >> "$work/trace"; fi
    echo 'Listening for events.' >&2
    if [ "$scenario" != silent ]; then
      type=com.github.pull_request.check_suite.status.changed.v1
      if [ "$scenario" = state ]; then type=com.github.pull_request.state.changed.v1; fi
      case " $* " in
        *' --jq .type '*) echo "$type" ;;
        *) printf '{"type":"%s"}\n' "$type" ;;
      esac
    fi
    # No further events. A stale read must recover before timeout.
    exit 8 ;;
  'pr view')
    if [ "$5" = url ]; then echo https://github.com/example/repo/pull/1; exit; fi
    echo read >> "$work/trace"
    if [ "$scenario" = push ] && [ -f "$work/confirmed" ]; then
      printf 'OPEN\nabcdef0123456789012345678901234567890123\n'
    else
      printf 'OPEN\n0123456789012345678901234567890123456789\n'
    fi
    case "$scenario" in
      empty) [ -f "$work/confirmed" ] || exit 0 ;;
      pending) printf 'pending\tCI\tin_progress\n'; exit ;;
      complete)
        if [ -f "$work/attached" ]; then printf 'pass\tCI\tsuccess\n'; exit; fi
        touch "$work/attached" ;;
    esac
    if [ "$scenario" = runs ] || [ -f "$work/confirmed" ]; then
      printf 'pass\tCI\tsuccess\n'
    else
      printf 'pending\tCI\tin_progress\n'
    fi ;;
  'run list')
    if [ "$scenario" = complete ] || [ -f "$work/confirmed" ]; then echo 0; else echo 1; fi ;;
  *) exit 1 ;;
esac
SH
chmod +x "$work/gh" "$work/sleep"

check() {
  export scenario=$1
  rm -f "$work/confirmed" "$work/attached"
  : > "$work/trace"
  status=0
  .agents/skills/pr-checks/wait-for-checks.sh 1 > "$work/out" 2> "$work/err" || status=$?
  if [ "$status" != "$2" ] || [ "$(cat "$work/trace")" != "$3" ]; then
    echo "$scenario: unexpected exit $status or read sequence" >&2
    cat "$work/out" "$work/err" "$work/trace" >&2
    exit 1
  fi
}

check checks 0 $'read\nread\nsleep 1\nread'
check runs 0 $'read\nread\nsleep 1\nread'
grep -Eq 'T[0-9]{2}:[0-9]{2}:[0-9]{2}Z gh: com\.github\.pull_request\.check_suite\.status\.changed\.v1$' "$work/err"
grep -Fq 'immediate checks=1 pending=0 unfinished_runs=1' "$work/err"
grep -Fq 'confirmation checks=1 pending=0 unfinished_runs=0' "$work/err"
check silent 2 $'read\nread'
check pending 2 $'read\nread\nsleep 1\nread\nread'
grep -Fq 'confirmation checks=1 pending=1' "$work/err"
check empty 0 $'read\nread\nsleep 1\nread'
check complete 0 $'read\nread'
check state 2 $'read\nread\nread'
check push 0 $'listen\nread\nread\nsleep 1\nread\nlisten\nread'
