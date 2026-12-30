#!/usr/bin/env bash
set -euo pipefail
export MSYS2_ARG_CONV_EXCL="^TestPythonClient"
caseName=TestPythonClient/controller/commands/untrusted-client
selection='^TestPythonClient$/^controller$/^commands$/^untrusted-client$'
root=$(mktemp -d)
fail_case() {
  local mode=$1
  shift
  local log="$root/$mode.log"
  if AUTH_CONTROL=$mode go test -count=1 -v -run "$selection" ./acceptance > "$log" 2>&1; then
    echo "unexpected pass: $mode"
    exit 1
  fi
  for expected in "--- FAIL: $caseName (" "$@"; do
    grep -Fq -- "$expected" "$log" || { tail -25 "$log"; exit 1; }
  done
  echo "Confirmed rejection of $mode control: $*"
}
fail_case trusted 'want exit 2' 'exit_code": 0'
fail_case missing 'expected uncertain submission' 'missing-controller.py' "can't open file"
fail_case http 'expected uncertain submission' 'submission connection lost' 'HTTP 500: internal: injected'
fail_case history 'processes after untrusted submission: got'
fail_case followup 'exit status 2, want exit 0'
AUTH_CONTROL=delayed go test -count=5 -v -run "$selection" ./acceptance > "$root/delay.log" 2>&1 || { tail -30 "$root/delay.log"; exit 1; }
grep 'SERVER refusals' "$root/delay.log"
test "$(grep -Fc -- "--- PASS: $caseName (" "$root/delay.log")" -eq 5
if [[ ${RUNNER_OS:-} == Windows ]]; then
  grep -Eq 'BODY_ABORTS=[1-9][0-9]* oldMatch=false' "$root/delay.log"
fi
