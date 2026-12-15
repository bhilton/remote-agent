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
       TestProgramLookupOutsideTheRefusal TestProcessOutlivesTheAgent TestFileIsWrittenReadAndRemoved)
selection=$(IFS='|'; echo "${tests[*]}")
if [[ ${2:-} == full ]]; then selection='.*'; fi
PATH=$guest_path "$suite" -test.timeout=10m -test.v -test.run="^($selection)$" | tee run.log
grep -Fq "$revision" run.log
# An empty Go test selection succeeds. Require a pass for each named case.
for test in "${tests[@]}"; do
    grep -Fq -- "--- PASS: $test (" run.log
done
PATH=$guest_path "$suite" -test.list='^Test' > cases.log
if grep -E '^Test(Controller|PerformanceExperiment|TransportMeasurements|SuiteDoesNotImportInternalPackages|ShippedPackagesLinkOnlyAgreedModules|SystemdExperimentNeedsNoExternalModules)$' cases.log; then
    echo 'Build-only case in portable suite' >&2
    exit 1
fi
grep -q '^TestFullDiskUpload' cases.log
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
