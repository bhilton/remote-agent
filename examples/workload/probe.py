"""Exercise the prepared framework against a disposable local mTLS agent."""

import functools
import http.server
import os
import sys
import threading
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from dataclasses import fields
from pathlib import Path
from time import monotonic
from unittest.mock import patch
from zipfile import ZipFile

from installed import installed_client
from probe_handles import Process, parents, wait, win
from reference.build_sample import digest as file_digest
from reference.sample_dependency import read_marker
from reference.workload_sdk import decode_result
from trial_controller import Controller

url, credentials, binary, scratch, fixtures = sys.argv[1:6]
root = Path(scratch)
source = Path(fixtures)


def connect():
    return installed_client(url, Path(credentials))


def workspace(argv):
    return Path(argv[argv.index("--workspace") + 1])


def attempt(client, manifest, digest, controller):
    info = client.inspect()
    assert info.process_containment == ("job_object" if win else "cgroup")
    return controller.run(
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
                template = Path("trial_plugin.py").read_text()
                assert template.count('MODE = "duration"') == 1
                data = template.replace(
                    'MODE = "duration"', f'MODE = "{mode}"'
                ).encode()
                compile(data, name, "exec")
            dst.writestr(name, data)
    archive = base / "project.zip"
    prefix = (source / "workload.yaml").read_text().split("project: {")[0]
    manifest = (
        prefix
        + f"project: {{url: project.zip, bytes: {archive.stat().st_size}, sha256: {file_digest(archive)}}}\n"
    ).encode()
    (base / "workload.yaml").write_bytes(manifest)
    return file_digest(base / "workload.yaml")


def observe(fault, process_id, path, stack, ctrl):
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
    wait(lambda: ctrl.live_count >= 2, "missing live events", 8)
    assert ctrl.live.events[:2] == ACTIVE
    pid, entered = map(int, (ctrl.directory / "entry").read_text().split())
    assert pid == ctrl.worker.pid and entered < int((path / "launch").read_text())
    assert ctrl.worker.poll() is None and monotonic() < ctrl.until
    assert all(not p.gone() for p in pins.values())
    if fault == "kill":
        trees["A"][-1].kill()
    if fault in ("healthy", "stall"):
        wait(lambda: all(p.gone() for p in trees["A"]), "A still running")
        assert all(not p.gone() for p in trees["B"])
        # The plugin never waits for this observer. Fail if we missed the window.
        assert not (path / "continue").exists()
    return pins


ACTIVE = [("progress", "service active"), ("progress", "both active")]


def trial(mode, url, digest, fault):
    directory = root / f"{mode}-{fault}"
    directory.mkdir()
    ctrl = Controller(
        directory,
        "healthy" if fault == "healthy" else "stall",
        4 if fault == "deadline" else 30,
    )
    jobs = []
    with connect() as client, ExitStack() as stack, ThreadPoolExecutor(1) as pool:
        start = client.processes.start

        def watch(request):
            process = start(request)
            if request.argv[1] == "run":
                jobs.append(
                    pool.submit(
                        observe,
                        fault,
                        process.id,
                        workspace(request.argv) / "operations",
                        stack,
                        ctrl,
                    )
                )
            return process

        with patch.object(client.processes, "start", watch):
            result = attempt(client, url + "/" + mode + "/workload.yaml", digest, ctrl)
        phase = result.run
        assert result.prepare.success and phase and len(jobs) == 1, result
        pins = jobs[0].result()
        wait(lambda: all(pin.gone() for pin in pins.values()), "survivors")
        p = phase.process
        assert p and p.state == "finished", phase
        latest = client.processes.get(p.id)
        # A finished Linux command may still be awaiting cgroup verification.
        changed = {
            f.name for f in fields(p) if getattr(p, f.name) != getattr(latest, f.name)
        }
        assert changed <= {"cleanup"}, changed
        assert latest.cleanup == (None if win else phase.cleanup)
        assert not phase.deadline_expired and not phase.error, phase
        assert p.cleanup is None if win else phase.cleanup == "confirmed"
        assert ctrl.observed - ctrl.started < 30 and ctrl.worker.poll() is not None
        assert ctrl.delivery == ("complete" if fault == "healthy" else "unknown")
        assert ctrl.killed == (fault != "healthy")
        assert ctrl.expired == (fault == "deadline")
        if ctrl.expired:
            assert ctrl.until <= ctrl.stop_at < ctrl.until + 1
            assert p.outcome == "stopped" and phase.observed_stop.reason == "client", (
                phase
            )
        else:
            assert p.outcome == "exited" and phase.observed_stop is None, phase
            assert p.exit_code is not None and (p.exit_code == 0) == result.success
        path = Path(result.workspace) / "operations"
        assert (path.parent / "events.jsonl").read_bytes() == ctrl.final.raw
        complete = fault in ("healthy", "stall")
        assert phase.evidence.complete == complete
        assert result.success == (complete and mode == "duration")
        assert len(list(path.glob("*.entry"))) == int(complete)
        expected = ACTIVE.copy()
        verdict = "indeterminate"
        if complete:
            a = decode_result((path / "A/result.json").read_bytes(), "A", mode, 4500)
            assert a.reason == mode and a.forced and a.passed == result.success
            verdict = "passed" if a.passed else "failed"
            expected.extend(
                [
                    ("progress" if a.passed else "failure", mode),
                    ("progress", "diagnostic complete"),
                    ("terminal", verdict),
                ]
            )
            for op, limit in (("B", 30000), ("C", 5000)):
                r = decode_result(
                    (path / op / "result.json").read_bytes(), op, "timeout", limit
                )
                assert r.passed and not r.forced
            token = (path / "challenge").read_bytes()
            assert len(token) == 16
            for role in ("toolB", "childB"):
                assert (path / (role + ".reply")).read_bytes() == token and not (
                    path / (role + ".term")
                ).exists()
        else:
            assert not any(
                (path / name).exists() for name in ("continue", "C", "toolC.pid")
            )
            if fault == "kill":
                assert not (path / "A/result.json").exists()
        assert ctrl.final.events == expected and phase.evidence.verdict == verdict
        print(
            "PASS",
            mode,
            fault,
            p.outcome,
            p.exit_code,
            verdict,
            ctrl.delivery,
            len(pins),
            p.cleanup,
            latest.cleanup,
            round(ctrl.observed - ctrl.started, 3),
            flush=True,
        )


with http.server.ThreadingHTTPServer(
    ("127.0.0.1", 0),
    functools.partial(http.server.SimpleHTTPRequestHandler, directory=source),
) as server:
    threading.Thread(target=server.serve_forever, daemon=True).start()
    for mode in ("duration", "timeout"):
        digest = package(mode)
        for fault in ("healthy", "stall", "kill", "deadline"):
            trial(mode, f"http://127.0.0.1:{server.server_port}", digest, fault)
    server.shutdown()
