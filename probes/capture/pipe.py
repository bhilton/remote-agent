"""Check the lifetime costs of a prospective pipe cap outside the agent."""

import errno
import fcntl
import os
import select
import subprocess
import sys
import tempfile
import termios
import time
from pathlib import Path


def wait_file(path):
    """Bound a gate or completion wait."""
    until = time.monotonic() + 5
    while not path.exists():
        if time.monotonic() >= until:
            raise TimeoutError(path.name)
        time.sleep(0.01)


def produce(root):
    """Emit a burst, then leave a helper holding the write end."""
    left = 4194304
    while left:
        left -= os.write(1, b"x" * min(left, 65536))
    if os.fork():
        return
    wait_file(root / "go")
    try:
        assert os.write(1, b"tail") == 4
        result = "delivered"
    except BrokenPipeError as exc:
        assert exc.errno == errno.EPIPE
        result = "EPIPE"
    (root / "result").write_text(result)
    os._exit(0)


def sample(root, close):
    """Pause at a cap, resume draining, then check for EOF after parent exit."""
    with subprocess.Popen(
        [sys.executable, "-B", __file__, root], stdout=subprocess.PIPE, bufsize=0
    ) as p:
        out = p.stdout
        capacity = fcntl.fcntl(out, fcntl.F_GETPIPE_SZ)
        assert capacity < 4194304 - 524288
        total = 0
        while total < 524288:
            buf = out.read(524288 - total)
            assert buf
            total += len(buf)
        # A full pipe shows the writer hit backpressure during the pause.
        time.sleep(0.25)
        queued = int.from_bytes(
            fcntl.ioctl(out, termios.FIONREAD, bytes(4)), sys.byteorder
        )
        assert p.poll() is None and queued == capacity, (queued, capacity)
        while total < 4194304:
            buf = out.read(65536)
            assert buf
            total += len(buf)
        assert p.wait(timeout=5) == 0
        assert not select.select([out], [], [], 0.25)[0]
        if close:
            out.close()
        (root / "go").touch()
        wait_file(root / "result")
        result = (root / "result").read_text()
        assert result == ("EPIPE" if close else "delivered")
        if not close:
            assert out.read() == b"tail"
        print("pipe", capacity, queued, total, result, flush=True)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("requires assertions")
    if len(sys.argv) > 1:
        produce(Path(sys.argv[1]))
    else:
        for _ in range(3):
            for close in (False, True):
                with tempfile.TemporaryDirectory() as folder:
                    sample(Path(folder), close)
