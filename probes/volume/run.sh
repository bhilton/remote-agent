#!/bin/sh
# Run inside an ordinary account's disposable Ubuntu guest beside agent and probe.py.
set -eu
here=$(dirname "$(realpath "$0")")
scratch=$(mktemp -d)
volume=$scratch/volume
mkdir "$volume"
sudo -n mount -t tmpfs -o "size=4M,nr_inodes=192,uid=$(id -u),mode=0700,nosuid,nodev,noexec" tmpfs "$volume"
trap 'sudo -n umount "$volume" && rmdir "$volume"' EXIT
echo "$scratch"
systemd-run --user --quiet --pipe --wait --collect -p Delegate=yes -p RuntimeMaxSec=75 -p TimeoutStopSec=3 -p KillMode=control-group python3 -B "$here/probe.py" "$scratch" "$@"
