"""Control disposable attempts externally and check sibling isolation."""

import ctypes
import os
import select
import signal
import time
import uuid
from pathlib import Path

win = os.name == "nt"
if win:
    k = ctypes.WinDLL("kernel32", use_last_error=True)
    k.OpenProcess.restype = ctypes.c_void_p


def wait(check, label, seconds=15):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if value := check():
            return value
        time.sleep(0.002)
    raise TimeoutError(label)


class Process:
    def __init__(self, pid, stack):
        self.pid = pid
        if win:
            self.h = ctypes.c_void_p(k.OpenProcess(0x100000 | 0x400 | 1, 0, pid))
            assert self.h.value
            stack.callback(k.CloseHandle, self.h)
            inside = ctypes.c_int()
            assert k.IsProcessInJob(self.h, None, ctypes.byref(inside)) and inside.value
        else:
            self.h = os.pidfd_open(pid)
            stack.callback(os.close, self.h)
            self.group = (
                Path("/sys/fs/cgroup")
                / Path(f"/proc/{pid}/cgroup").read_text().strip()[4:]
            )
        assert not self.gone()

    def gone(self):
        if win:
            status = k.WaitForSingleObject(self.h, 0)
            assert status in (0, 258)
            return status == 0
        return bool(select.select([self.h], [], [], 0)[0])

    def kill(self):
        if win:
            assert k.TerminateProcess(self.h, 89)
        else:
            signal.pidfd_send_signal(self.h, signal.SIGKILL)


def parents():
    if not win:
        return lambda pid: int(
            Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[1]
        )
    # PROCESSENTRY32W on 64-bit Windows, including the pointer-sized heap ID.
    k.CreateToolhelp32Snapshot.restype = ctypes.c_void_p
    handle = ctypes.c_void_p(k.CreateToolhelp32Snapshot(2, 0))
    entry = (ctypes.c_uint32 * 142)()
    entry[0] = ctypes.sizeof(entry)
    mapping = {}
    try:
        more = k.Process32FirstW(handle, ctypes.byref(entry))
        while more:
            mapping[entry[2]] = entry[8]
            more = k.Process32NextW(handle, ctypes.byref(entry))
    finally:
        k.CloseHandle(handle)
    return mapping.__getitem__


def text(path):
    try:
        return path.read_text().strip()
    except FileNotFoundError, PermissionError:
        return ""


def challenge(root, role):
    token = uuid.uuid4().hex
    marker = root / "next"
    marker.write_text(token)

    def publish():
        try:
            return marker.replace(root / (role + ".ask"))
        except PermissionError:
            # The sibling can still have the previous challenge open on Windows.
            return None

    wait(publish, role + " challenge publication", 5)
    wait(lambda: text(root / (role + ".reply")) == token, role + " challenge", 5)
