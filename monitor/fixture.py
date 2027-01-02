"""Run as either the CSV writer or a separately tracked witness."""

import os
from pathlib import Path
import signal
import sys
from time import monotonic, sleep

stop = False


def requested(number, frame):
    """Keep file I/O out of the signal handler."""
    global stop
    stop = True


def lock(file):
    """Hold an exclusive byte until the handle closes."""
    if os.name == "nt":
        import msvcrt

        msvcrt.locking(file.fileno(), msvcrt.LK_NBLCK, 1)
    else:
        import fcntl

        fcntl.flock(file, fcntl.LOCK_EX | fcntl.LOCK_NB)


def wait(name):
    """Bound the fixture even if the controller disappears."""
    end = monotonic() + 12
    while not Path(name).exists():
        if monotonic() >= end:
            raise TimeoutError(name)
        sleep(0.01)


def witness():
    """Prove liveness and writer lock state on each fresh challenge."""
    for stage in ("before", "after"):
        wait(stage)
        token = Path(stage).read_bytes()
        with Path("writer.lock").open("r+b") as f:
            try:
                lock(f)
            except OSError:
                assert stage == "before"
                result = b"busy"
            else:
                assert stage == "after"
                result = b"free:" + Path("samples.csv").read_bytes()
        tmp = Path("pending")
        tmp.write_bytes(token + b":" + result)
        tmp.rename(stage + ".reply")
    wait("finish")
    assert not stop


def monitor(mode):
    """Append flushed samples, then follow the selected shutdown path."""
    with Path("writer.lock").open("xb") as owner, Path("samples.csv").open("xb") as f:
        lock(owner)
        f.write(b"kind,count\n")
        n = 0
        while not stop:
            n += 1
            f.write(f"sample,{n}\n".encode())
            f.flush()
            if n == 2:
                Path("ready").touch()
            sleep(0.03)
        Path("notified").touch()
        if mode == "graceful":
            wait("release")
        if mode in ("graceful", "final_hang"):
            f.write(f"final,{n}\n".encode())
        if mode == "torn":
            f.write(f"final,{n}".encode())
        f.flush()
        if mode in ("prefix", "torn", "final_hang"):
            wait("never")


signal.signal(signal.SIGTERM, requested)
if os.name == "nt":
    signal.signal(signal.SIGBREAK, requested)
if sys.argv[1] == "witness":
    witness()
else:
    monitor(sys.argv[1])
