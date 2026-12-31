#!/bin/sh
# Use only inside a disposable single-user guest with a delegated user manager.
set -eu
here=$(dirname "$(realpath "$0")")
scratch=$(mktemp -d)
echo "$scratch"
mkdir "$scratch/statefs" "$scratch/bulk"
mount_test() {
    sudo -n mount -t tmpfs -o "size=4M,nr_inodes=512,uid=$(id -u),mode=0700,nosuid,nodev,noexec" tmpfs "$1"
}
mount_test "$scratch/statefs"
trap 'sudo -n umount "$scratch/statefs"' EXIT
mount_test "$scratch/bulk"
trap 'sudo -n umount "$scratch/bulk"; sudo -n umount "$scratch/statefs"' EXIT
systemd-run --user --quiet --pipe --wait --collect -p Delegate=yes -p RuntimeMaxSec=60 -p TimeoutStopSec=3 -p KillMode=control-group python3 -B "$here/probe.py" "$scratch" "$@"
