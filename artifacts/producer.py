"""Create stable test artifacts and hold one required report unreadable."""

import os
from pathlib import Path
from time import monotonic, sleep


def await_marker(name):
    """Bound the fixture independently of the controller."""
    end = monotonic() + 100
    while not Path(name).exists():
        if monotonic() >= end:
            raise TimeoutError(name)
        sleep(0.03)


def dump(value):
    """Replace the whole file with a distinct same-size generation."""
    with Path("next").open("wb") as f:
        for _ in range(32):
            f.write(value * 1048576)
    os.replace("next", "dump.bin")


for i in range(300):
    p = Path("logs") / str(i // 100) / f"{i:03}.log"
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_bytes(f"{i:03}\n".encode() * 256)
Path("logs/ignore.log").write_bytes(b"excluded")
dump(b"A")
report = Path("z-required.txt")
report.write_bytes(b"passed\n")
if os.name == "nt":
    import ctypes
    from ctypes import wintypes

    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    create = kernel.CreateFileW
    create.argtypes = (
        wintypes.LPCWSTR,
        wintypes.DWORD,
        wintypes.DWORD,
        ctypes.c_void_p,
        wintypes.DWORD,
        wintypes.DWORD,
        wintypes.HANDLE,
    )
    create.restype = wintypes.HANDLE
    handle = create(str(report), 0x40000000, 6, None, 3, 128, None)
    if handle == wintypes.HANDLE(-1).value:
        raise ctypes.WinError(ctypes.get_last_error())
else:
    report.chmod(0o200)
try:
    Path("ready").touch()
    await_marker("release")
finally:
    if os.name == "nt":
        assert kernel.CloseHandle(wintypes.HANDLE(handle))
    else:
        report.chmod(0o600)
Path("available").touch()
await_marker("replace")
dump(b"B")
Path("replaced").touch()
