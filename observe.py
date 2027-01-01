"""Control disposable attempts externally and check sibling isolation."""

import contextlib, ctypes, functools, hashlib, http.server, io, json, os, select, signal
import subprocess, sys, tempfile, threading, time, zipfile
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


def variant(source, mode, dest):
    # Only instrument the submitted plugin. Keep SDK, tools and executable intact.
    with (
        zipfile.ZipFile(source / "project.zip") as src,
        zipfile.ZipFile(dest / "project.zip", "w") as dst,
    ):
        for name in src.namelist():
            data = src.read(name)
            if name == "plugin.py":
                text = data.decode().replace(
                    "    sdk = Operations",
                    """    launch = asyncio.create_subprocess_exec
    async def monitor(*args, **kw):
        p = await launch(*args, **kw)
        name=next(x[5:] for x in args if isinstance(x,str) and x.startswith('--id='))
        sample_dependency.publish(root / f"exec{name}.pid", str(p.pid).encode())
        return p
    asyncio.create_subprocess_exec = monitor
    sdk = Operations""",
                )
                if mode == "early":
                    text = text.replace(
                        "        return sample_dependency.command",
                        """        if op=="A": return [sys.executable, "-I", "-c", "pass"]
        return sample_dependency.command""",
                    )
                if mode == "timeout":
                    text = text.replace('mode="duration"', 'mode="timeout"')
                if mode == "fork":
                    code = """import os,signal,sys,time,pathlib,subprocess
root=pathlib.Path(sys.argv[1])
def mark(n): (root/(n+'.pid')).write_text(str(os.getpid()))
def stop(*a):
 if not sys.argv[2]:
  subprocess.Popen([sys.executable,'-I','-c',sys.argv[3],sys.argv[1],'late'])
  while not (root/'late.pid').exists(): time.sleep(.001)
  sys.exit(0)
signal.signal(signal.SIGTERM,stop)
if not sys.argv[2]: subprocess.Popen([sys.executable,'-I','-c',sys.argv[3],sys.argv[1],'childA'], start_new_session=True)
mark(sys.argv[2] or 'toolA')
time.sleep(50)"""
                    text = text.replace(
                        "        return sample_dependency.command",
                        f"""        if op=="A": return [sys.executable, "-I","-c",{code!r},str(root),"",{code!r}]
        return sample_dependency.command""",
                    )
                if mode == "corrupt":
                    text = text.replace(
                        "    sdk = Operations",
                        """    import workload_sdk
    read=workload_sdk._read
    def damage(path,*a):
        if path.parent.name=="A": path.write_bytes(b"bad")
        return read(path,*a)
    workload_sdk._read=damage
    sdk = Operations""",
                    )
                data = text.encode()
            dst.writestr(name, data)
    data = (dest / "project.zip").read_bytes()
    manifest = (
        (source / "workload.yaml").read_text().split("project: {")[0]
        + f"project: {{url: project.zip, bytes: {len(data)}, sha256: {hashlib.sha256(data).hexdigest()}}}\n"
    )
    (dest / "workload.yaml").write_bytes(manifest.encode())
    return hashlib.sha256(manifest.encode()).hexdigest()


def trial(mode, base, stack):
    exe = Path(sys.argv[1]).resolve()
    source = Path(sys.argv[2]).resolve()
    for name in ("uv", "python.zip"):
        os.link(source / name, base / name)
    digest = variant(source, mode, base)
    workspace = base / "new attempt"
    flags = [
        "--workspace",
        str(workspace),
        "--attempt",
        "test",
        "--sha256",
        digest,
        "--timeout",
        "60s",
    ]
    with http.server.ThreadingHTTPServer(
        ("127.0.0.1", 0),
        functools.partial(http.server.SimpleHTTPRequestHandler, directory=base),
    ) as s:
        threading.Thread(target=s.serve_forever, daemon=True).start()
        subprocess.run(
            [
                exe,
                "prepare",
                "--manifest",
                f"http://127.0.0.1:{s.server_port}/workload.yaml",
                *flags,
            ],
            check=True,
            timeout=90,
        )
        s.shutdown()
    run = subprocess.Popen([exe, "run", *flags])
    stack.callback(lambda: run.kill() if run.poll() is None else None)
    root = workspace / "operations"
    handles = {}

    def pin(role):
        path = root / (role + ".pid")

        def read():
            try:
                return path.read_text()
            except FileNotFoundError, PermissionError:
                return None

        handles[role] = Process(int(wait(read, role)), stack)
        return handles[role]

    for name in ["plugin", "execB", "toolB", "childB"]:
        pin(name)
    if mode != "early":
        for name in ["execA", "toolA", "childA"]:
            pin(name)
        if not win:
            parent = handles["plugin"].group
            assert handles["toolA"].group != handles["toolB"].group
            for op in ["A", "B"]:
                assert handles["exec" + op].group == parent
                assert handles["tool" + op].group.parent == parent
                assert handles["tool" + op].group == handles["child" + op].group
                assert os.getsid(handles["child" + op].pid) == handles["child" + op].pid
            outer = os.open(parent / "cgroup.kill", os.O_WRONLY)
            stack.callback(os.close, outer)
    if mode == "fork":
        assert pin("late").group == handles["toolA"].group
    if mode == "hang":
        signal.pidfd_send_signal(handles["execA"].h, signal.SIGSTOP)
    if mode in ["execA", "plugin"]:
        handles[mode].kill()
    if mode == "run":
        run.kill()
        run.wait(5)
        if not win:
            os.write(outer, b"1")
    success = mode in ["normal", "fork"]
    if success:
        wait((root / "continue").exists, "continue")
        assert all(
            h.gone()
            for name, h in handles.items()
            if name.endswith("A") or name == "late"
        )
        for name in ["toolB", "childB"]:
            assert not handles[name].gone()
            assert (root / (name + ".reply")).read_bytes() == (
                root / "challenge"
            ).read_bytes()
            assert not (root / (name + ".term")).exists()
        assert (root / "A/result.json").stat().st_mtime_ns <= (
            root / "continue"
        ).stat().st_mtime_ns
    status = run.wait(timeout=25)
    assert (status == 0) == success, (mode, status)
    assert (root / "C").exists() == success
    assert (root / "continue").exists() == success
    if mode in ["early", "timeout"]:
        assert json.loads((root / "A/result.json").read_bytes())["reason"] == (
            "exit" if mode == "early" else "timeout"
        )
    for role, h in handles.items():
        wait(h.gone, role + " survived", 5)
    if not win and mode != "run":
        assert not handles["plugin"].group.exists()
    print("OBSERVED", mode, status, len(handles), flush=True)


if __name__ == "__main__":
    assert __debug__
    for mode in ["normal", "early", "timeout", "corrupt", "execA", "plugin", "run"] + (
        [] if win else ["fork", "hang"]
    ):
        print("testing", mode, flush=True)
        with (
            tempfile.TemporaryDirectory(dir=sys.argv[2]) as tmp,
            contextlib.ExitStack() as stack,
        ):
            trial(mode, Path(tmp), stack)
