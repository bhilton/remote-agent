"""Exercise the prepared framework against a disposable local mTLS agent."""

import functools
import hashlib
import http.server
import os
import sys
import threading
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from pathlib import Path
from unittest.mock import patch
from zipfile import ZipFile

import prepared
import prepared_evidence
from installed import installed_client
from probe_handles import Process, parents, wait, win
from reference.sample_dependency import read_marker
from reference.workload_sdk import decode_result

url, credentials, binary, scratch, fixtures = sys.argv[1:6]
root = Path(scratch)
source = Path(fixtures)


def connect():
    return installed_client(url, Path(credentials))


def workspace(argv):
    return Path(argv[argv.index("--workspace") + 1])


def attempt(client, manifest, digest):
    info = client.inspect()
    assert info.process_containment == ("job_object" if win else "cgroup")
    return prepared.run_prepared(
        client=client,
        executor=Path(binary),
        remote_root=str(root),
        target=(info.os, info.arch),
        expected_version=info.version,
        expected_boot_mode=info.boot_mode,
        manifest_url=manifest,
        digest=digest,
    )


def marker(path):
    data = read_marker(path)
    return int(data) if data is not None else None


def plugin(text, mode):
    if mode == "baseline":
        return text
    text = text.replace('mode="duration"', 'mode="timeout"')
    if mode == "reject":
        return text
    text = text.replace("if not a.passed or", 'if a.passed or a.reason != "timeout" or')
    text = text.replace(
        'raise RuntimeError("sibling failed")',
        """raise RuntimeError("sibling failed")
    (root / "failed-A-timeout").touch()
    raise RuntimeError("A timed out after verified drain")""",
    )
    # Count actual tool entries independently of the SDK operation ID.
    code = """import pathlib,sys,uuid,sample_dependency
root=pathlib.Path(sys.argv[1])
(root / str(uuid.uuid4())).with_suffix('.entry').touch(exist_ok=False)
sample_dependency.tool(root,'C')"""
    text = text.replace(
        "        return sample_dependency.command",
        f"""        if op=="C": return [sys.executable,"-I","-c",{code!r},str(root)]
        return sample_dependency.command""",
    )
    if mode in ("missing", "corrupt"):
        damage = "path.unlink()" if mode == "missing" else 'path.write_bytes(b"bad")'
        text = text.replace(
            "    sdk = Operations",
            f"""    import workload_sdk
    read = workload_sdk._read
    def fault(path,*args):
        if path.parent.name == "A":
            original = read(path,*args)
            assert not original.passed and original.reason == "timeout"
            {damage}
            (root / "injected").touch()
        return read(path,*args)
    workload_sdk._read=fault
    sdk = Operations""",
        )
    return text


def package(mode):
    base = source / mode
    base.mkdir()
    for name in ("uv", "python.zip"):
        os.link(source / name, base / name)
    with (
        ZipFile(source / "project.zip") as src,
        ZipFile(base / "project.zip", "x") as dst,
    ):
        for name in src.namelist():
            data = src.read(name)
            if name == "plugin.py":
                data = plugin(data.decode(), mode).encode()
                compile(data, name, "exec")
            dst.writestr(name, data)
    data = (base / "project.zip").read_bytes()
    prefix = (source / "workload.yaml").read_text().split("project: {")[0]
    manifest = (
        prefix
        + f"project: {{url: project.zip, bytes: {len(data)}, sha256: {hashlib.sha256(data).hexdigest()}}}\n"
    ).encode()
    (base / "workload.yaml").write_bytes(manifest)
    return hashlib.sha256(manifest).hexdigest()


def observe(mode, process_id, path, stack):
    with connect() as client:
        outer = wait(lambda: client.processes.get(process_id).pid, "outer")
    pins = {outer: Process(outer, stack)}
    ids = {}
    for role in ("plugin", "toolB", "childB", "toolA", "childA"):
        pid = wait(lambda: marker(path / (role + ".pid")), role)
        ids[role] = pid
        pins[pid] = Process(pid, stack)
    parent = parents()

    def chain(role, target):
        pid = ids[role]
        members = []
        while pid != target:
            assert len(members) < 10 and pid > 1
            if pid not in pins:
                pins[pid] = Process(pid, stack)
            members.append(pins[pid])
            pid = parent(pid)
        return members

    chain("plugin", outer)
    trees = {}
    for op in "AB":
        trees[op] = chain("child" + op, ids["plugin"])
        assert pins[ids["tool" + op]] in trees[op] and len(trees[op]) >= 3
        if not win:
            child = pins[ids["child" + op]]
            assert child.group == pins[ids["tool" + op]].group
            assert os.getsid(child.pid) == child.pid
    if not win:
        assert pins[ids["toolA"]].group != pins[ids["toolB"]].group
    assert all(not p.gone() for p in pins.values())
    if mode == "kill":
        trees["A"][-1].kill()
    if mode == "recover":
        wait(lambda: all(p.gone() for p in trees["A"]), "A still running")
        assert all(not p.gone() for p in trees["B"])
        # The plugin never waits for this observer. Fail if we missed the window.
        assert not (path / "continue").exists()
    return pins


def trial(mode, url):
    digest = package(mode)
    jobs = []
    with connect() as client, ExitStack() as stack, ThreadPoolExecutor(1) as pool:
        start = client.processes.start

        def watch(request):
            process = start(request)
            if request.argv[1] == "run":
                jobs.append(
                    pool.submit(
                        observe,
                        mode,
                        process.id,
                        workspace(request.argv) / "operations",
                        stack,
                    )
                )
            return process

        expected = {} if mode == "baseline" else {"A": ("timeout", 3000)}
        with (
            patch.dict(prepared_evidence._OPERATIONS, expected),
            patch.object(client.processes, "start", watch),
        ):
            result = attempt(client, url + "/" + mode + "/workload.yaml", digest)
        phase = result.run
        assert result.prepare.success and phase and len(jobs) == 1, result
        pins = jobs[0].result()
        wait(lambda: all(pin.gone() for pin in pins.values()), "survivors")
        p = phase.process
        assert (
            p
            and p.state == "finished"
            and p.outcome == "exited"
            and phase.observed_stop is None
        ), phase
        assert not phase.deadline_expired and not phase.error, phase
        assert p.cleanup is None if win else phase.cleanup == "confirmed"
        assert (
            result.success == (mode == "baseline")
            and (p.exit_code == 0) == result.success
            and p.exit_code is not None
        ), phase
        path = Path(result.workspace) / "operations"
        files = phase.evidence.files
        if mode in ("reject", "recover"):
            a = decode_result(files["operations/A/result.json"], "A", "timeout", 3000)
            assert a.reason == "timeout" and not a.passed and a.forced
            assert phase.evidence.verdict == "failed"
        if mode in ("missing", "corrupt"):
            assert (path / "injected").exists()
        if mode == "corrupt":
            assert files["operations/A/result.json"] == b"bad"
        if mode in ("missing", "kill"):
            assert not (path / "A/result.json").exists()
        entries = list(path.glob("*.entry"))
        assert len(entries) == int(mode == "recover")
        assert (path / "failed-A-timeout").exists() == (mode == "recover")
        if mode in ("baseline", "recover"):
            assert phase.evidence.complete and (path / "toolC.pid").exists(), phase
            for op, limit in (("B", 30000), ("C", 5000)):
                r = decode_result(
                    files[f"operations/{op}/result.json"], op, "timeout", limit
                )
                assert r.passed and not r.forced
            token = files["operations/challenge"]
            assert len(token) == 16
            for role in ("toolB", "childB"):
                assert (
                    files[f"operations/{role}.reply"] == token
                    and not (path / (role + ".term")).exists()
                )
        else:
            assert not any(
                (path / name).exists() for name in ("continue", "C", "toolC.pid")
            )
        print(
            "PASS",
            mode,
            "exit",
            p.exit_code,
            "cleanup",
            phase.cleanup,
            "pins",
            len(pins),
            "C",
            int((path / "toolC.pid").exists()),
            "verdict",
            phase.evidence.verdict,
            flush=True,
        )


with http.server.ThreadingHTTPServer(
    ("127.0.0.1", 0),
    functools.partial(http.server.SimpleHTTPRequestHandler, directory=source),
) as server:
    threading.Thread(target=server.serve_forever, daemon=True).start()
    for case in ("baseline", "reject", "recover", "missing", "corrupt", "kill"):
        trial(case, f"http://127.0.0.1:{server.server_port}")
    server.shutdown()
