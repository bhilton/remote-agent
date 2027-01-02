"""Produce a deterministic, lane-specific stream with a known first record."""

import sys
import time


def blocks(kind, lane):
    """Return the expected blocks for one command."""
    count = 32 if kind == "noisy" else 1
    for i in range(count):
        yield f"{lane}-{i:02d}\n".encode() * (2048 if count > 1 else 1)


if __name__ == "__main__":
    kind, lane = sys.argv[1:]
    if kind == "quiet":
        time.sleep(5.25)
    for block in blocks(kind, lane):
        sys.stdout.buffer.write(block)
        sys.stdout.buffer.flush()
        if kind == "noisy":
            time.sleep(0.04)
