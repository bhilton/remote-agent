"""Compare individual downloads, selected archives and offset recovery."""

from contextlib import ExitStack
import json
import hashlib
import tarfile
from io import BytesIO
from pathlib import Path, PurePosixPath
import subprocess
import sys
from time import monotonic, sleep
from remote_agent import (
    AgentError,
    RemoteAgentError,
    Client,
    StartRequest,
    new_request_id,
)


def wait(fn):
    """Bound readiness and cleanup polls."""
    end = monotonic() + 8
    while monotonic() < end:
        try:
            if value := fn():
                return value
        except AgentError as e:
            if e.code != "file_not_found":
                raise
        sleep(0.03)
    raise TimeoutError(fn)


def local(stack, d):
    """Start a loopback agent on the disposable hosted runner."""
    creds = d / "credentials"
    p = creds / "agent"
    cfg = d / "agent.json"
    cfg.write_text(
        json.dumps(
            dict(
                listen="127.0.0.1:0",
                state_dir="state",
                tls=dict(
                    certificate=str(p / "agent.crt"),
                    private_key=str(p / "agent.key"),
                    client_ca=str(p / "client-ca.crt"),
                ),
            )
        )
    )
    server = subprocess.Popen([d / "agent.exe", "serve", "--config", cfg])
    stack.callback(server.wait, 6)
    stack.callback(server.terminate)

    def address():
        assert server.poll() is None
        try:
            info = json.loads((d / "state/agent/listen.json").read_bytes())
        except FileNotFoundError, PermissionError:
            return None
        if info["pid"] == server.pid:
            return info["address"]

    keys = creds / "controller"
    return wait(address), keys, keys / "agent-ca.crt", d, sys._base_executable


logs = {f"logs/{i // 100}/{i:03}.log": f"{i:03}\n".encode() * 256 for i in range(300)}
required = "z-required.txt"
optional = "optional.txt"
report = b"passed\n"
size = 32 * 1048576
connects = 0


def audit(event, args):
    """Count controller socket attempts without recording addresses."""
    global connects
    if event == "socket.connect":
        connects += 1


def read(c, name):
    """Retain a small file only through successful completion."""
    with c.files.read(str(root / name)) as src:
        data = b"".join(src)
        assert len(data) == src.end_offset
        return data


def archive(c, with_report, fail=False):
    """Drain HTTP before accepting any members from this small tar."""
    patterns = ["logs/**/*.log", "logs/0/*.log", optional]
    if with_report:
        patterns.append(required)
    buf = BytesIO()
    try:
        with c.files.archive(
            str(root), include=patterns, exclude=["logs/ignore.log"]
        ) as src:
            for chunk in src:
                buf.write(chunk)
    except RemoteAgentError as e:
        if not fail or not buf.tell():
            raise
        return dict(error=type(e).__name__, discarded=buf.tell())
    assert not fail
    length = buf.tell()
    buf.seek(0)
    saved = {}
    with tarfile.open(fileobj=buf, mode="r:") as tar:
        for item in tar:
            assert item.isfile() and item.name not in saved and item.size <= 1024
            saved[item.name] = tar.extractfile(item).read()
    assert saved == (logs | ({required: report} if with_report else {}))
    return dict(count=len(saved), bytes=length)


def error(c, name, expected):
    """Check one direct diagnostic without guessing why a tar ended."""
    try:
        read(c, name)
    except AgentError as exc:
        assert exc.code == expected, (exc.status, exc.code)
        return [exc.status, exc.code]
    raise AssertionError(name)


def compare(c, method, round_no):
    """Measure the same 300 small reads or one selected tar including checks."""
    prior = connects
    start = monotonic()
    if method == "files":
        saved = {k: read(c, k) for k in logs}
        assert saved == logs
        result = dict(count=len(saved), bytes=sum(map(len, saved.values())))
    else:
        result = archive(c, False)
    record(
        method,
        **result,
        ms=round(1000 * (monotonic() - start), 3),
        connections=connects - prior,
        round=round_no,
    )


def checkpoint(name):
    """Preserve only saved bytes after a downloader dies."""
    path = d / name
    spec = dict(path=root / "dump.bin", connection=connection, dest=path)
    ret = subprocess.run(
        [sys.executable, "artifacts/interrupt.py"],
        input=json.dumps(spec, default=str),
        text=True,
        timeout=25,
    )
    assert ret.returncode == 71 and path.stat().st_size == 8 * 1048576 + 17
    return path


def digest(value):
    """Derive the expected digest independently of downloaded content."""
    check = hashlib.sha256()
    for _ in range(32):
        check.update(value * 1048576)
    return check.hexdigest()


def download(c, path, kind):
    """Check the whole staged file against independently known generations."""
    offset = path.stat().st_size if path.exists() else 0
    with (
        c.files.read(str(root / "dump.bin"), offset=offset) as src,
        path.open("ab") as dest,
    ):
        assert src.end_offset == size
        for block in src:
            dest.write(block)
    assert path.stat().st_size == size
    with path.open("rb") as f:
        got = hashlib.file_digest(f, "sha256").hexdigest()
    valid = got == digest(b"A" if kind == "stable" else b"B")
    if kind == "changed":
        assert not valid and got != digest(b"A")
    else:
        assert valid
    record(kind, offset=offset, received=size - offset, sha256=got, valid=valid)


def record(case, **kwargs):
    """Save only public observations, excluding paths and credentials."""
    print(
        json.dumps(dict(os=info.os, arch=info.arch, case=case, **kwargs)),
        file=out,
        flush=True,
    )


def run(c):
    """Collect a known manifest and isolate retries by artifact."""
    c.files.mkdir(str(root), exclusive=True)
    c.files.write(str(root / "producer.py"), Path("artifacts/producer.py").read_bytes())
    task = c.processes.start(
        StartRequest(
            request_id=new_request_id(),
            expected_instance_id=info.instance_id,
            cwd=str(root),
            argv=[python, "producer.py"],
            timeout_seconds=180,
        )
    )
    wait(lambda: c.files.stat(str(root / "ready")))
    listing = c.files.list(str(root), recursive=True)
    assert listing.complete
    assert sum(e.type == "file" for e in listing.entries) == 305
    assert any(
        e.path.endswith(required) and e.size == len(report) for e in listing.entries
    )
    record("inventory", files=305, complete=listing.complete)
    record("combined", **archive(c, True, True))
    record(
        "individual",
        required=error(
            c, required, "file_in_use" if info.os == "windows" else "permission_denied"
        ),
        optional=error(c, optional, "file_not_found"),
    )
    # A valid tar can still be missing a required member. Reuse the
    # optional path under a stricter manifest without changing the source.
    with c.files.archive(str(root), include=[optional]) as src:
        empty = b"".join(src)
    with tarfile.open(fileobj=BytesIO(empty), mode="r:") as tar:
        missing = {optional} - set(tar.getnames())
    assert missing == {optional}
    record("empty", bytes=len(empty), missing=sorted(missing))
    for i in range(4):
        for method in ("files", "tar") if i % 2 == 0 else ("tar", "files"):
            compare(c, method, i)
    c.files.write(str(root / "release"), b"")
    wait(lambda: c.files.stat(str(root / "available")))
    assert read(c, required) == report
    record("repair", bytes=len(report))
    record("control", **archive(c, True))
    if len(sys.argv) > 2:
        # Retain the exact root only locally to replay the log pair over netem.
        (d / "root").write_text(str(root))
    download(c, checkpoint("part1"), "stable")
    path = checkpoint("part2")
    c.files.write(str(root / "replace"), b"")
    wait(lambda: c.files.stat(str(root / "replaced")))
    download(c, path, "changed")
    download(c, d / "fresh", "restart")
    final = c.processes.wait(task.id, timeout_seconds=5)
    assert final.outcome == "exited" and final.exit_code == 0


sys.addaudithook(audit)
with ExitStack() as stack:
    d = Path(sys.argv[1]).resolve()
    if len(sys.argv) > 2:
        address, keys, ca, base, python = (
            "127.0.0.1:29488",
            d,
            d / "ca.crt",
            PurePosixPath("/tmp/artifact252"),
            "/usr/bin/python3",
        )
    else:
        address, keys, ca, base, python = local(stack, d)
    root = base / new_request_id()
    connection = dict(
        origin="https://" + address,
        ca=ca,
        cert=keys / "client.crt",
        key=keys / "client.key",
        connect_timeout=3,
        read_timeout=15,
    )
    with Client(**connection) as c:
        info = c.inspect()
        with (d / "rows.jsonl").open("x") as out:
            if len(sys.argv) > 3:
                root = PurePosixPath((d / "root").read_text())
                assert c.files.stat(str(root / "ready"))
                for i in range(4):
                    for method in ("files", "tar") if i % 2 == 0 else ("tar", "files"):
                        compare(c, method, i)
            else:
                run(c)
