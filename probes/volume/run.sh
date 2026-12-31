#!/bin/sh
# Run inside an ordinary account's disposable Ubuntu guest beside agent and probe.py.
set -eu
here=$(dirname "$(realpath "$0")")
scratch=$(mktemp -d)
volume=$scratch/volume
mkdir "$volume"
image=$scratch/volume.img
fallocate -l 32M "$image"
test -f "$image"
mkfs.ext4 -q -m 0 -b 4096 "$image"
sudo -n mount -t ext4 -o loop,nosuid,nodev,noexec "$image" "$volume"
trap 'sudo -n umount "$volume" && rmdir "$volume" && rm "$image"' EXIT
sudo -n chown "$(id -u)" "$volume"
echo "$scratch"
systemd-run --user --quiet --pipe --wait --collect -p Delegate=yes -p RuntimeMaxSec=75 -p TimeoutStopSec=3 -p KillMode=control-group python3 -B "$here/probe.py" "$scratch" "$@"
