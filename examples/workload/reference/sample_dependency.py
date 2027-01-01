"""A pair of tools that keep serving requests while a sibling is stopped."""

import os
import signal
import subprocess
import sys
import time
from pathlib import Path
from types import FrameType


def command(root: Path, op: str, role: str = "tool") -> list[str]:
    """Run the installed tool with the prepared interpreter."""
    return [
        sys.executable,
        "-I",
        "-m",
        "sample_dependency",
        role,
        str(root),
        op,
        "argument with spaces",
    ]


def publish(path: Path, data: bytes) -> None:
    """Publish a complete marker so a reader cannot observe a partial PID."""
    pending = path.with_name(path.name + ".tmp")
    pending.write_bytes(data)
    pending.rename(path)


def read_marker(path: Path) -> bytes | None:
    """Return a marker or let the caller's bounded poll try again."""
    try:
        return path.read_bytes()
    except FileNotFoundError, PermissionError:
        # Windows can expose a renamed file before releasing delete access.
        return None


def _serve(root: Path, role: str) -> None:
    def stopped(signum: int, frame: FrameType | None) -> None:
        (root / f"{role}.term").touch()

    signal.signal(signal.SIGTERM, stopped)
    if sys.platform == "win32":
        signal.signal(signal.SIGBREAK, stopped)

    publish(root / f"{role}.pid", str(os.getpid()).encode())
    challenge = root / "challenge"
    reply = root / f"{role}.reply"
    while True:
        if role == "toolA" and (root / "toolA.term").exists():
            return
        # A's child resists TERM even after its parent exits.
        if role.endswith("B"):
            if not reply.exists() and (token := read_marker(challenge)):
                publish(reply, token)
            if (root / "finish").exists():
                return
        time.sleep(0.02)


def tool(root: Path, op: str) -> None:
    """Expose process identities and demonstrate isolated timeout and drain."""
    if op == "C":
        publish(root / "toolC.pid", str(os.getpid()).encode())
        return
    # Diagnostics can look like results. Only exec's private file counts.
    print(
        '{"version":1,"id":"A","mode":"timeout","limit_ms":1,"reason":"exit",'
        '"exit_code":0,"forced":false,"cleanup":"confirmed"}',
        flush=True,
    )
    child = subprocess.Popen(
        command(root, op, "child"), start_new_session=sys.platform == "linux"
    )
    _serve(root, "tool" + op)
    if op == "B" and child.wait(timeout=3) != 0:
        raise RuntimeError("B child failed")


def main() -> None:
    """Dispatch a tool or one of its children."""
    role, directory, operation, value = sys.argv[1:]
    if value != "argument with spaces":
        raise ValueError("lost argument boundary")
    if role == "tool":
        tool(Path(directory), operation)
    elif role == "child":
        _serve(Path(directory), "child" + operation)
    else:
        raise ValueError("unexpected role")


if __name__ == "__main__":
    main()
