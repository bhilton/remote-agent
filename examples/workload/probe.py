"""Exercise the prepared framework against a disposable local mTLS agent."""

import functools
import hashlib
import http.server
import os
import json
import prepared_evidence
import subprocess
import sys
import threading
from contextlib import ExitStack
from dataclasses import replace
from pathlib import Path
from unittest.mock import patch

import prepared

from installed import installed_client
from installed_failures import _matching_ids
from probe_handles import Process, wait, win, parents
from remote_agent import StartRequest, TransportError

url, credentials, binary, scratch, fixtures = sys.argv[1:6]
root = Path(scratch)
source = Path(fixtures)
digest = hashlib.sha256((source / "workload.yaml").read_bytes()).hexdigest()


def connect():
    return installed_client(url, Path(credentials))


def workspace(argv):
    return Path(argv[argv.index("--workspace") + 1])


def attempt(client, manifest):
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
    try:
        return int(path.read_bytes())
    except PermissionError, FileNotFoundError:
        return None


def pin(client, process_id, stack):
    snapshot = wait(
        lambda: current if (current := client.processes.get(process_id)).pid else None,
        "outer PID",
    )
    pins = [Process(snapshot.pid, stack)]
    operations = workspace(snapshot.argv) / "operations"
    for role in ("plugin", "toolA", "childA", "toolB", "childB"):
        pid = wait(lambda role=role: marker(operations / (role + ".pid")), role, 8)
        pins.append(Process(pid, stack))
    # Pin both exec supervisors plus any Python venv redirectors.
    parent = parents()
    by_pid = {p.pid: p for p in pins}
    for tool in pins[2], pins[4], pins[1], pins[3], pins[5]:
        pid = parent(tool.pid)
        while pid not in by_pid:
            assert pid > 1 and len(by_pid) < 20
            by_pid[pid] = Process(pid, stack)
            pid = parent(pid)
    pins = list(by_pid.values())
    assert len(pins) >= 8
    assert all(not pin.gone() for pin in pins)
    return pins


def drained(pins):
    wait(lambda: all(pin.gone() for pin in pins), "pinned survivors")
    print("Verified exit on", len(pins), "original handles", flush=True)


def detail(client, process_id):
    process = client.processes.get(process_id)
    print(
        "observed",
        process.state,
        process.outcome,
        process.exit_code,
        process.cleanup,
        process.stop,
        flush=True,
    )
    if process.stderr:
        with client.processes.stderr(process.id) as stream:
            print("diagnostics", b"".join(stream)[-1000:], flush=True)
    return process


def lost_replies(manifest):
    with connect() as client:
        posted = []

        def lose(request):
            # Close the submitting pool before looking up the command.
            with connect() as transient:
                process = transient.processes.start(request)
            posted.append((request.request_id, process.id))
            raise TransportError("injected loss after acceptance")

        with patch.object(client.processes, "start", side_effect=lose):
            result = attempt(client, manifest)
        for request_id, process_id in posted:
            detail(client, process_id)
            assert _matching_ids(client, request_id) == [process_id]
        assert result.success, result
        assert len(posted) == 2 and posted[0][0] != posted[1][0]
        assert [p.request_id for p in (result.prepare, result.run)] == [
            row[0] for row in posted
        ]
        print("PASS lost prepare and run replies, one command each", flush=True)

        # Inject evidence faults only after observing real successful commands.
        tree = Path(result.workspace) / "operations"
        def collect():
            return prepared_evidence.collect(client, result.workspace, "run", result.attempt, digest, 10)
        marker = tree / "childB.term"
        marker.touch()
        late = collect()
        assert late.complete and late.verdict == "failed", late
        marker.unlink()
        record = tree / "A" / "result.json"
        report = json.loads(record.read_bytes())
        report.update(reason="exit", forced=False, exit_code=0)
        record.write_text(json.dumps(report), encoding="utf-8")
        (tree / "C" / "result.json").unlink()
        early = collect()
        assert not early.complete and early.verdict == "failed", early
        print("PASS marker and incomplete failure evidence", flush=True)


def stop_both(manifest):
    with connect() as client, ExitStack() as stack:
        start = client.processes.start
        pins = []

        def stop(request):
            process = start(request)
            if request.argv[1] == "run":
                try:
                    pins.extend(pin(client, process.id, stack))
                finally:
                    client.processes.stop(process.id)
            return process

        with patch.object(client.processes, "start", side_effect=stop):
            result = attempt(client, manifest)
        assert not result.success and result.run and len(pins) >= 8, result
        process = detail(client, result.run.process.id)
        assert process.stop.reason == "client" and process.outcome == "stopped"
        drained(pins)
        print(
            "PASS stop while both tools active, reported cleanup",
            result.run.cleanup,
            flush=True,
        )


def die(manifest):
    with connect() as client:
        start = client.processes.start

        def submit(request):
            if request.argv[1] == "run":
                # Preserve the long executor deadline. Only the agent can expire first.
                process = start(replace(request, timeout_seconds=2))
                (root / "accepted").write_text(process.id, encoding="utf-8")
                os._exit(73)
            return start(request)

        with patch.object(client.processes, "start", side_effect=submit):
            raise AssertionError(attempt(client, manifest))


def lose_controller(manifest):
    with connect() as observer, ExitStack() as stack:
        child = subprocess.run(
            [sys.executable, "-E", "-s", *sys.argv, manifest], timeout=130
        )
        assert child.returncode == 73, child.returncode
        process_id = (root / "accepted").read_text(encoding="utf-8")
        pins = pin(observer, process_id, stack)
        observer.processes.wait(process_id, timeout_seconds=30)
        process = detail(observer, process_id)
        assert process.timeout_seconds == 2 and process.stop.reason == "timeout"
        assert process.outcome == "timed_out"
        drained(pins)
        print("PASS abrupt controller death, remote timeout", flush=True)


def kill_preparation(manifest):
    # The real prepare exits immediately after rename. Hold its enclosing
    # command open only after the real executable has returned successfully.
    marker = root / "prepared"
    hold = (
        "import pathlib, subprocess, sys, time; "
        "subprocess.run(sys.argv[2:], check=True); "
        "pathlib.Path(sys.argv[1]).touch(); time.sleep(120)"
    )

    def wrap(*args, **kwargs):
        request = StartRequest(*args, **kwargs)
        assert request.argv[1] == "prepare"
        return replace(
            request, argv=(sys.executable, "-I", "-c", hold, str(marker), *request.argv)
        )

    with connect() as client, ExitStack() as stack:
        start = client.processes.start
        killed = []

        def kill(request):
            process = start(request)
            wait(marker.exists, "real prepare", 75)
            assert (workspace(request.argv) / "ready.json").is_file()
            handle = Process(client.processes.get(process.id).pid, stack)
            handle.kill()
            drained([handle])
            killed.append(process.id)
            return process

        with (
            patch.object(prepared, "StartRequest", side_effect=wrap),
            patch.object(client.processes, "start", side_effect=kill) as posted,
        ):
            result = attempt(client, manifest)
        assert (
            len(killed) == posted.call_count == 1
            and result.run is None
            and not result.success
        ), result
        process = detail(client, killed[0])
        assert process.state == "finished" and process.exit_code != 0
        assert result.prepare.evidence.complete, result
        print("PASS killed outer prepare after publication, no run", flush=True)


if __name__ == "__main__":
    if len(sys.argv) == 7:
        die(sys.argv[-1])
    handler = functools.partial(
        http.server.SimpleHTTPRequestHandler, directory=str(source)
    )
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        manifest = f"http://127.0.0.1:{server.server_port}/workload.yaml"
        try:
            lost_replies(manifest)
            kill_preparation(manifest)
            stop_both(manifest)
            lose_controller(manifest)
        finally:
            server.shutdown()
