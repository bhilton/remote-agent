#!/usr/bin/env bash
# Exercise the unpacked suite as a caller without Go or a checkout (QA-1, PLAT-1, ADR 0022).
set -euo pipefail
archive=$1
revision=$(git rev-parse HEAD)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/package [1]" "$scratch/caller"
tar -xzf "$archive" -C "$scratch/package [1]"
root="$scratch/package [1]"
ext=$(go env GOEXE)
suite="$root/acceptance.test$ext"
if [[ $ext == .exe ]]; then
    guest_path='/c/Windows/System32:/c/Windows'
else
    # Hosted Ubuntu can have Go in /usr/bin alongside the script tools.
    guest_path="$scratch/bin"
    mkdir "$guest_path"
    for tool in bash tr; do
        ln -s "$(type -P "$tool")" "$guest_path/$tool"
    done
fi
# Putting testprog on the caller PATH must not change lookup expectations.
guest_path="$root:$guest_path"
cd "$scratch/caller"
if PATH=$guest_path command -v go; then
    echo 'Go is visible on the guest PATH' >&2
    exit 1
fi
tests=(TestAgentDescribesItself TestProgramWithoutDirectoryIsRefusedWhenEnvSetsPath
       TestProgramLookupOutsideTheRefusal TestProcessOutlivesTheAgent TestFileIsWrittenReadAndRemoved
       TestFrameworkWorkflow)
selection=$(IFS='|'; echo "${tests[*]}")
if [[ ${2:-} == full ]]; then selection='.*'; fi
PATH=$guest_path REMOTE_AGENT_SYSTEMD=0 "$suite" -test.timeout=10m -test.v -test.run="^($selection)$" | tee run.log
grep -Fq "$revision" run.log
# An empty Go test selection succeeds. Require a pass for each named case.
for test in "${tests[@]}"; do
    grep -Fq -- "--- PASS: $test (" run.log
done
# Storage contention in other cases can delay the final journal flush.
# Qualify PROC-9 on its own, keeping every sample and rejecting skipped modes.
PATH=$guest_path "$suite" -test.v -test.timeout=2m -test.count=5 \
    -test.run='^TestProcessCompletionLatency$' -qualify-proc9 | tee latency.log
for mode in dev tls; do
    test "$(grep -Fc -- "--- PASS: TestProcessCompletionLatency/$mode (" latency.log)" -eq 5
done

PATH=$guest_path "$suite" -test.list='^Test' > cases.log
if grep -E '^Test(PythonClient|PerformanceExperiment|TransportMeasurements|SuiteDoesNotImportInternalPackages|ShippedPackagesLinkOnlyAgreedModules)$' cases.log; then
    echo 'Build-only case in portable suite' >&2
    exit 1
fi
grep -q '^TestFullDiskUpload' cases.log
# The marker is delayed on purpose. Require the diagnostic as well as
# failure so an unknown flag or a broken bundle cannot satisfy this check.
if PATH=$guest_path "$suite" -test.timeout=30s -test.run='^TestDelayedMarker$' -helper-timeout=10ms > short.log 2>&1; then
    echo 'Delayed marker unexpectedly met the short helper timeout' >&2
    exit 1
fi
grep -F '10ms' short.log | grep -F 'gate' || { cat short.log; exit 1; }
# A child expiring during the one-second grace period cannot prove
# the runner forced it to exit. Exercise the actual cleanup path once.
if [[ ${2:-} == full ]]; then
    if PATH=$guest_path "$suite" -test.timeout=2m -helper-timeout=500ms \
        -test.run='^TestLeftoverProcessesThatDoNotEndAreKilled$' > child.log 2>&1; then
        echo 'Helper expiry counted as a forced stop' >&2
        exit 1
    fi
    grep -F 'helper expired:' child.log | grep -F '500ms' || { cat child.log; exit 1; }
fi
PATH=$guest_path "$suite" -test.v -test.timeout=2m \
    -startup-timeout=40s -shutdown-timeout=40s -request-timeout=70s \
    -process-timeout=70s -helper-timeout=90s \
    -test.run='^Test(DelayedMarker|ProcessPastItsDeadlineIsStopped)$' | tee waits.log
for test in TestDelayedMarker TestProcessPastItsDeadlineIsStopped; do
    grep -Fq -- "--- PASS: $test (" waits.log
done
if PATH=$guest_path "$suite" -test.run='^$' -request-timeout=25h > invalid.log 2>&1; then
    echo 'Suite accepted an excessive request timeout' >&2
    exit 1
fi
grep -F 'request-timeout' invalid.log | grep -F '25h' || { cat invalid.log; exit 1; }
# Even an empty selection must reject a broken package before running cases.
check_invalid() {
    local file=$1
    mv "$root/$file" "$root/removed"
    if [[ $# == 2 ]]; then printf '%s\n' "$2" > "$root/$file"; fi
    if PATH=$guest_path "$suite" -test.run='^$' > failure.log 2>&1; then
        echo "Suite accepted broken $file" >&2
        exit 1
    fi
    grep -F "${file##*/}" failure.log || { cat failure.log; exit 1; }
    mv -f "$root/removed" "$root/$file"
}
check_invalid "testprog$ext"
check_invalid "remote-agent$ext"
check_invalid revision.txt 0000000000000000000000000000000000000000
check_invalid api/openapi.yaml invalid
check_invalid docs/design.md invalid
check_invalid docs/adr

if [[ $(go env GOOS) == linux ]]; then
    check_invalid deploy/systemd/remote-agent.service
    PATH=$guest_path REMOTE_AGENT_SYSTEMD=0 "$suite" -test.v -test.run='^TestSystemdLifecycle$' | tee disabled.log
    grep -Fq -- '--- SKIP: TestSystemdLifecycle (' disabled.log
    if [[ ${REMOTE_AGENT_SYSTEMD:-} == 1 ]]; then
        # Capture the ordinary account before elevation. The controller
        # needs root to install the units and inspect both service trees.
        sudo env REMOTE_AGENT_SYSTEMD=1 REMOTE_AGENT_SYSTEMD_UID="$(id -u)" \
            REMOTE_AGENT_SYSTEMD_GID="$(id -g)" "$suite" -test.timeout=5m -test.v \
            -test.run='^TestSystemdLifecycle$' | tee service.log
        grep -Fq -- '--- PASS: TestSystemdLifecycle/placement-failure (' service.log
        for event in restart stop-start kill-main ordinary/{restart,stop-start,kill-main}; do
            grep -Fq -- "--- PASS: TestSystemdLifecycle/$event (" service.log
            for check in inherited new_group new_session replay sibling stop; do
                grep -Fq -- "--- PASS: TestSystemdLifecycle/$event/$check (" service.log
            done
        done
        # Only cleanup stops the service in this case. A short observation
        # limit must still leave time to remove the root service.
        sudo env REMOTE_AGENT_SYSTEMD=1 "$suite" -test.timeout=5m -test.v -shutdown-timeout=1ns \
            -test.run='^TestSystemdLifecycle$/^restart$' | tee cleanup.log
        grep -Fq -- '--- PASS: TestSystemdLifecycle/restart (' cleanup.log
    fi
fi
