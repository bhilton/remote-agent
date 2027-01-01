"""Disposable control-path probe. All file barriers are local to the test."""

import json
import os
import subprocess
import sys
import sysconfig
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from pathlib import Path
from threading import Event, Thread
from time import monotonic, sleep
from unittest.mock import patch

from triallib import bin_dir, connect, launch, terminate, wait

from remote_agent import LogData, LogFound, OutputData, StartRequest, new_request_id

sample = Path(__file__).resolve().parent / "examples/workload"
sys.path.insert(0, str(sample))
import supervision
from callbacks import Delivery
from framework import Workload
from observer import Observer

command = [sys.executable, str(Path(__file__).resolve())]
block = bytes(range(256)) * 64


def fixture(root):
    """Keep two streams busy before, during and after the concurrent tools."""
    events = (sample / "testdata/success.jsonl").read_bytes().splitlines(keepends=True)
    (root / "events").write_bytes(b"".join(events[:2]))
    passed = False
    tool = None
    with (root / "busy").open("wb", buffering=0) as log:
        for n in range(4000):
            data = n.to_bytes(8, "big") + block
            log.write(data)
            sys.stdout.buffer.write(data)
            sys.stdout.buffer.flush()
            if tool is None and (root / "go").exists():
                tool = subprocess.Popen(
                    [
                        sys.executable,
                        "-I",
                        sample / "reference/plugin.py",
                        bin_dir / "workload.exe",
                        root / "ops",
                        "60000",
                    ],
                    stdout=sys.stderr,
                )
            if tool and not passed and tool.poll() is not None:
                assert tool.returncode == 0
                (root / "passed").touch()
                passed = True
            if passed and (root / "release").exists():
                return
            sleep(0.01)
    raise TimeoutError


def chunks(stream, closed=None):
    """Reject discontinuities even if later data resumes."""
    for batch in stream:
        # Require the quiet path. No more data may follow the last write.
        if closed is not None and not batch.events and closed.is_set():
            return
        for item in batch.events:
            if isinstance(item, LogData):
                yield item
            else:
                assert isinstance(item, LogFound), item


def worker(root, url, mode):
    """Exercise the real callback join separately from the second iterator."""

    (root / "worker.pid").write_text(str(os.getpid()))

    def pause(marker):
        (root / marker).touch()
        if mode == "stall":
            Event().wait()

    def callback(event):
        assert event.phase == "live"
        if event.sequence == 1:
            pause("callback")

    def read():
        with connect(url) as other, other.logs.follow([str(root / "busy")]) as stream:
            data = next(chunks(stream))
            assert data.offset == 0 and data.data
            pause("reader")
            (root / "returned").touch()

    reader = Thread(target=read, daemon=True)
    reader.start()
    delivery = Delivery(callback)
    with (
        connect(url) as client,
        Observer(
            client,
            Workload("fixture", 3, 10),
            root / "events",
            root / "saved",
            offer=delivery.offer,
        ) as observer,
    ):
        limit = monotonic() + 25
        observer.follow(limit)
        while len(observer.events) < 2:
            assert observer.receive(limit)
        assert [e.sequence for e in observer.events] == [1, 2]
    if mode == "healthy":
        reader.join(10)
        assert not reader.is_alive() and (root / "returned").exists()
    (root / "joining").touch()
    result = delivery.finish()
    assert result.complete and result.last_delivered_sequence == 2
    (root / "done").touch()


def collect(stream, data, closed, *, file=False):
    """Drain the log until a quiet batch after supervision."""
    with stream:
        for item in chunks(stream, closed) if file else stream:
            if isinstance(item, (LogData, OutputData)):
                assert item.offset == len(data)
                data.extend(item.data)
            if not file and closed.is_set():
                break


def trial(url, info, mode, expires, index):
    """Compare natural completion with a real controller-initiated stop."""
    root = bin_dir / str(index)
    (root / "ops").mkdir(parents=True)
    limit = 12 if expires else 30
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        timeout_seconds=limit,
        grace_seconds=0,
        argv=(*command, "fixture", str(root)),
    )
    row = dict(index=index, mode=mode, expires=expires)
    log, out = bytearray(), bytearray()
    path = [str(root / "busy")]
    closed = Event()
    with ExitStack() as stack:
        client = stack.enter_context(connect(url))
        check = stack.enter_context(connect(url))
        pool = stack.enter_context(ThreadPoolExecutor(3))
        # The Windows venv redirector can outlive or die separately from Python.
        child = subprocess.Popen(
            [
                sys._base_executable,
                "-I",
                "-c",
                "import sys,runpy; sys.path[:0]=sys.argv[1:3];"
                "del sys.argv[:3]; runpy.run_path(sys.argv[0],run_name='__main__')",
                str(sample.parents[1]),
                sysconfig.get_path("purelib"),
                command[1],
                "worker",
                root,
                url,
                mode,
            ]
        )
        stack.callback(terminate, child)
        futures = []
        start, stop = client.processes.start, client.processes.stop

        def barrier(pid):
            wait(
                lambda: (
                    all((root / f).exists() for f in ("callback", "reader", "joining"))
                    and log
                    and out
                )
            )
            assert int((root / "worker.pid").read_text()) == child.pid
            row["direct_worker"] = True
            row["ready"] = monotonic() - t
            before = len(log), len(out)
            row["before"] = before
            (root / "go").touch()
            wait(
                lambda: (
                    (root / "ops/childA.pid").exists()
                    and len(log) > before[0]
                    and len(out) > before[1]
                )
            )
            assert check.processes.get(pid).state == "running"
            row["during"] = len(log), len(out)
            wait(lambda: (root / "passed").exists())
            assert check.processes.get(pid).state == "running"
            row["passed"] = monotonic() - t
            row["after"] = len(log), len(out)
            assert all(a > b for a, b in zip(row["after"], row["during"], strict=True))
            if not expires:
                (root / "release").touch()

        def submit(req):
            # Separate the real deadlines without changing the submitted request.
            if expires:
                sleep(2)
            row["post"] = monotonic() - t
            p = start(req)
            row["id"] = p.id
            futures.append(
                pool.submit(
                    collect,
                    client.logs.follow(path, heartbeat_seconds=1),
                    log,
                    closed,
                    file=True,
                )
            )
            futures.append(
                pool.submit(
                    collect,
                    client.processes.follow_stdout(p.id, heartbeat_seconds=1),
                    out,
                    closed,
                )
            )
            futures.append(pool.submit(barrier, p.id))
            return p

        def halt(pid):
            row["stop"] = monotonic() - t
            row["at_stop"] = len(log), len(out)
            return stop(pid)

        with (
            patch.object(client.processes, "start", submit),
            patch.object(client.processes, "stop", halt),
        ):
            t = monotonic()
            obs = supervision.supervise(client, request, reconciliation_seconds=10)
            row["terminal"] = monotonic() - t
            row["at_terminal"] = len(log), len(out)
            closed.set()
        print(row, obs, flush=True)
        if (
            obs.process and obs.process.outcome != ("stopped" if expires else "exited")
        ) or (obs.process and obs.process.exit_code):
            with check.processes.stderr(obs.process.id) as errors:
                print(b"".join(errors)[-2500:], flush=True)
        assert not obs.error and obs.deadline_expired == expires
        for p in (obs.process, check.processes.get(row["id"])):
            assert (
                supervision.matches(request, p)
                and p.id == row["id"]
                and p.state == "finished"
            )
            if expires:
                assert limit <= row["stop"] < row["terminal"] < limit + row["post"]
                assert all(
                    a > b for a, b in zip(row["at_stop"], row["after"], strict=True)
                )
                assert (
                    p.outcome == "stopped"
                    and p.stop.reason == "client"
                    and p.stop.forced
                )
            else:
                assert p.outcome == "exited" and p.exit_code == 0 and not p.stop
        for f in futures:
            f.result(8)
        assert row["passed"] < row.get("stop", row["terminal"])
        full = bytearray()
        with check.logs.collect(path) as stream:
            for item in chunks(stream):
                assert item.offset == len(full)
                full.extend(item.data)
        with check.processes.stdout(p.id) as stream:
            stdout = b"".join(stream)
        assert (
            full == (root / "busy").read_bytes()
            and full == log
            and stdout.startswith(out)
        )
        assert full.startswith(stdout) and len(full) - len(stdout) <= len(block) + 8
        row.update(
            live=[len(log), len(out)],
            final=[len(full), len(stdout)],
            outcome=p.outcome,
            containment=info.process_containment,
            cleanup=p.cleanup,
            reason=p.stop.reason if p.stop else None,
            forced=p.stop.forced if p.stop else None,
        )
        u = monotonic()
        if mode == "stall":
            assert child.poll() is None and not (root / "returned").exists()
            try:
                child.wait(0.5)
                raise AssertionError("worker exited before watchdog")
            except subprocess.TimeoutExpired:
                terminate(child)
            assert child.returncode and not (root / "done").exists()
        else:
            assert child.wait(5) == 0 and (root / "done").exists()
        row["reap"] = monotonic() - u
        with (bin_dir / "rows.jsonl").open("a") as file:
            print(json.dumps(row), file=file)


def redirector():
    """Pin the interpreter before killing its launcher."""
    import _winapi
    import tempfile

    with tempfile.TemporaryDirectory() as temp:
        marker = Path(temp) / "ready"
        proc = subprocess.Popen(
            [
                sys.executable,
                "-c",
                "import os,sys,time,pathlib;"
                "pathlib.Path(sys.argv[1]).write_text(str(os.getpid()));"
                "time.sleep(30)",
                marker,
            ]
        )
        try:
            actual = int(wait(lambda: marker.read_text() if marker.exists() else None))
            handle = _winapi.OpenProcess(0x100001, False, actual)
            try:
                terminate(proc)
                status = _winapi.WaitForSingleObject(handle, 500)
                assert status in (0, 258)
                if status == 258:
                    _winapi.TerminateProcess(handle, 1)
                assert _winapi.WaitForSingleObject(handle, 5000) == 0
                (bin_dir / "redirector.txt").write_text(
                    f"distinct PID = {actual != proc.pid}, wait(500 ms) = {status}"
                )
            finally:
                _winapi.CloseHandle(handle)
        finally:
            terminate(proc)


if __name__ == "__main__":
    if len(sys.argv) > 1:
        if sys.argv[1] == "fixture":
            fixture(Path(sys.argv[2]))
        else:
            worker(Path(sys.argv[2]), *sys.argv[3:])
    else:
        import faulthandler

        faulthandler.dump_traceback_later(35, repeat=True, exit=True)
        if sys.platform == "win32":
            redirector()
        with ExitStack() as stack:
            info, url = launch(bin_dir, stack)
            for i, mode in enumerate(["healthy", "stall", "stall"]):
                for expiry in (False, True):
                    faulthandler.dump_traceback_later(35, exit=True)
                    trial(url, info, mode, expiry, i * 2 + int(expiry))
