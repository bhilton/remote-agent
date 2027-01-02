"""A disposable loopback service with an explicit application startup gate."""

import errno
import json
import os
from pathlib import Path
import signal
import socket
import sys
from time import monotonic, sleep

role, identity = sys.argv[1:]
stopping = False


def interrupt(number, frame):
    """Leave socket closure to the main loop."""
    global stopping
    stopping = True


def listener(port):
    """Use exclusive binding on Windows and allow Linux TIME_WAIT reuse."""
    s = socket.socket()
    try:
        if os.name == "nt":
            s.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        else:
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        s.bind(("127.0.0.1", port))
        s.listen()
        s.settimeout(0.05)
        return s
    except OSError:
        s.close()
        raise


def rebind():
    """Test the original target endpoint locally, independent of port forwarding."""
    port = int(Path("target.port").read_text())
    try:
        with listener(port):
            return "free"
    except OSError as exc:
        if exc.errno != errno.EADDRINUSE and getattr(exc, "winerror", None) not in (
            10048,
            10013,
        ):
            raise
        return "busy"


signal.signal(signal.SIGTERM, interrupt)
if os.name == "nt":
    signal.signal(signal.SIGBREAK, interrupt)
if role == "early":
    raise SystemExit(23)
end = monotonic() + 50
with listener(0) as server:
    tmp = Path(role + ".tmp")
    tmp.write_text(str(server.getsockname()[1]))
    tmp.rename(role + ".port")
    while not stopping and not Path(role + ".finish").exists():
        if monotonic() >= end:
            raise TimeoutError("fixture backstop")
        try:
            conn, _ = server.accept()
        except TimeoutError:
            continue
        with conn:
            conn.settimeout(2)
            with conn.makefile("rb") as stream:
                raw = stream.readline(256)
                if not raw:
                    continue
                token, op = json.loads(raw)
                if role == "target" and Path("stall").exists():
                    Path("blocked").touch()
                    while not stopping and monotonic() < end:
                        sleep(0.02)
                    continue
                status = (
                    "ready" if role == "peer" or Path("enable").exists() else "warming"
                )
                if role == "peer" and op == "check":
                    status = rebind()
                conn.sendall(json.dumps([identity, token, status]).encode() + b"\n")
