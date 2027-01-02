#!/bin/bash
set -eu
# Never shape the host network, even if isolation was unavailable.
test "$(readlink /proc/self/ns/net)" != "$1"
exec "$PWD/trial/env/bin/python" -u waits/probe.py trial "${@:2}"
