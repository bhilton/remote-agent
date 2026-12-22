#!/usr/bin/env bash
# Require the delegated Linux tests under both accounts (ADR 0051).
set -euo pipefail

run_tests() {
    local binary=$1
    shift
    local cases=() name selection
    for name in "$@"; do
        if [[ $name != */* ]]; then cases+=("$name"); fi
    done
    selection=$(IFS='|'; echo "${cases[*]}")
    # A pipe to tee can stay open indefinitely if a leaked child inherits it.
    local status=0
    REMOTE_AGENT_CGROUP=1 "$dir/$binary.test" -test.count=1 -test.parallel=8 \
        -test.v -test.timeout=4m -test.run="^($selection)$" >"$log" 2>&1 || status=$?
    cat "$log"
    if (( status != 0 )); then return "$status"; fi

    # Empty selections and skipped children both allow Go to report success.
    awk -v expected="$*" '
        /^[[:space:]]*--- SKIP:/ { skipped = 1 }
        /^[[:space:]]*--- PASS: [^ ]+ \([0-9]+\.[0-9]+s\)$/ { passed[$3] = 1 }
        END {
            n = split(expected, names)
            for (i = 1; i <= n; i++) {
                if (!(names[i] in passed)) {
                    print "Missing PASS for " names[i]
                    missing = 1
                }
            }
            exit (missing || skipped)
        }
    ' "$log"
}

check_survivors() {
    # A detached runner may still be exiting. Inspect from Bash itself so
    # the only PID allowed in the service is this shell, even during the read.
    local pids children
    shopt -s nullglob dotglob
    for attempt in {1..51}; do
        mapfile -t pids <"$group/cgroup.procs"
        children=("$group"/*/)
        if [[ ${pids[*]} == "$$" && ${#children[@]} == 0 ]]; then return; fi
        sleep 0.1
    done
    echo "Survivors in $group (shell $$): PIDs ${pids[*]}, groups ${children[*]}" >&2
    exit 1
}

if [[ ${1:-} == --service ]]; then
    dir=$2
    if [[ $EUID != "$3" ]]; then
        echo "Expected UID $3, got $EUID" >&2
        exit 1
    fi
    read -r membership </proc/self/cgroup
    group=/sys/fs/cgroup${membership#0::}
    echo "Delegated tests as UID $EUID in $group"
    if [[ $membership != 0::/*.service || ! -f $group/cgroup.controllers || ! -w $group ]] ||
        [[ $(systemctl show --property=Delegate --value "${group##*/}") != yes ]]; then
        echo "Expected a delegated cgroup v2 service" >&2
        exit 1
    fi
    log=$(mktemp)
    trap 'rm -f "$log"' EXIT
    run_tests cli TestContainmentProbeDelegated
    run_tests cgroup TestDelegatedOwnership
    run_tests runner TestCgroupDelegated \
        TestCgroupDelegated/{occupied,ownership_collision,exec_failure,stale_PID} \
        TestCgroupDelegated/{graceful,forced,zero_grace,deadline,exit,keep,mixed}{,/inherited,/new_group,/new_session}
    run_tests acceptance TestCgroupLifecycle \
        TestCgroupLifecycle/{graceful,forced,zero_grace,deadline,exit,mixed}{,/inherited,/new_group,/new_session} \
        TestCgroup{Retention,Recovery}{,/inherited,/new_group,/new_session} TestCgroupReplacedLock \
        TestCgroupConcurrentAdmission TestCgroupConcurrentAdmission/controller{,'#0'{1..7}}
    check_survivors
    echo "Delegated tests complete for UID $EUID"
    exit 0
fi

if [[ $# != 1 || $EUID == 0 ]]; then
    echo "Run as an ordinary user: bash $0 <directory containing test binaries>" >&2
    exit 1
fi
dir=$(realpath -e -- "$1")
script=$(realpath -e -- "$0")
log=$(mktemp)
trap 'rm -f "$log"' EXIT
for account in "$EUID" 0; do
    sudo -n systemd-run --wait --collect --pipe --uid="$account" \
        -p Delegate=yes -p RuntimeMaxSec=6min -p TimeoutStopSec=10s \
        /bin/bash "$script" --service "$dir" "$account" | tee "$log"
    # systemd can treat a signal as a clean stop before the audit ran.
    if ! grep -Fxq "Delegated tests complete for UID $account" "$log"; then
        echo "Service for UID $account ended before confirming cleanup" >&2
        exit 1
    fi
done
