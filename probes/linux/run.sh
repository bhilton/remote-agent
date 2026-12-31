#!/bin/sh
# From the repo root, supply the name of a running Ubuntu ARM64 Lima guest.
set -eu
guest=${1:?provide Lima instance}
build=$(mktemp -d)
trap 'rm -f "$build/agent" "$build/fixture" "$build/observe.py"; rmdir "$build"' EXIT
export CGO_ENABLED=0 GOOS=linux GOARCH=arm64
go build -o "$build/agent" ./cmd/remote-agent
go build -o "$build/fixture" ./probes/linux
cp probes/linux/observe.py "$build"
COPYFILE_DISABLE=1 tar --no-xattrs -C "$build" -cf - agent fixture observe.py |
    limactl shell --workdir=/tmp "$guest" sh -ec '
        work=$(mktemp -d)
        trap "rm -f $work/agent $work/fixture $work/observe.py; rmdir $work" EXIT
        tar -C "$work" -xf -
        systemd-run --user --quiet --pipe --wait --collect -p Delegate=yes -p RuntimeMaxSec=90 python3 "$work/observe.py"
    '
