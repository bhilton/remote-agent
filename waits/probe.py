"""Measure verified control and output over loopback mutual TLS."""

import json
import os
import ssl
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from datetime import datetime
from pathlib import Path
from threading import Barrier, Lock
from time import monotonic, sleep

from producer import blocks
from urllib3 import HTTPSConnectionPool

from remote_agent import (
    Client,
    OutputData,
    StartRequest,
    new_request_id,
)


def wait(fn):
    """Bound readiness and cleanup polls."""
    end = monotonic() + 80
    while monotonic() < end:
        if value := fn():
            return value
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
    return wait(address), keys, server.pid


lock = Lock()
totals = dict(calls=0, connects=0, sent=0, received=0)


def count(key, n):
    with lock:
        totals[key] += n


def audit(event, args):
    if event == "socket.connect":
        count("connects", 1)


send, receive, request = (
    ssl.SSLSocket.send,
    ssl.SSLSocket.recv_into,
    HTTPSConnectionPool.urlopen,
)


def sent(*args, **kw):
    n = send(*args, **kw)
    count("sent", n)
    return n


def received(*args, **kw):
    n = receive(*args, **kw)
    count("received", n)
    return n


def call(*args, **kw):
    count("calls", 1)
    return request(*args, **kw)


def snapshot():
    data = totals.copy()
    if sys.platform == "linux":
        root = Path(f"/proc/{pid}")
        stat = (root / "stat").read_text().rsplit(")", 1)[1].split()
        data["cpu_ms"] = (
            (int(stat[11]) + int(stat[12])) * 1000 / os.sysconf("SC_CLK_TCK")
        )
        for line in (root / "io").read_text().splitlines():
            key, value = line.split(": ")
            if key in ("read_bytes", "write_bytes"):
                data[key] = int(value)
    return data


def emit(before, **row):
    delta = {k: v - before[k] for k, v in snapshot().items()}
    assert delta["sent"] > 0 and delta["received"] > 0
    if sys.platform == "linux":
        row["rss_pages"] = int(Path(f"/proc/{pid}/statm").read_text().split()[1])
    out.write(json.dumps(dict(delay=delay, **row, **delta)) + "\n")
    out.flush()
    return delta


def command(kind, lane):
    return StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=(
            sys._base_executable,
            str(Path(__file__).with_name("producer.py").resolve()),
            kind,
            lane,
        ),
        timeout_seconds=20,
    )


def run(client, kind, lane, method, gate, readers):
    req = command(kind, lane)
    expected = b"".join(blocks(kind, lane))
    data = bytearray()
    first = None

    def append(chunk):
        nonlocal first
        data.extend(chunk)
        if first is None and b"\n" in data:
            first = monotonic()

    def live(proc_id):
        with client.processes.follow_stdout(proc_id) as stream:
            for event in stream:
                if isinstance(event, OutputData):
                    assert event.offset == len(data)
                    append(event.data)
                assert monotonic() - start < 30

    gate.wait(timeout=10)
    start = monotonic()
    inline = method in ("inline", "getinline")
    p = client.processes.start(
        req,
        wait_seconds=1 if method == "inline" else None,
        include_output=method == "inline",
    )
    terminal = p.state == "finished"
    task = readers.submit(live, p.id) if method == "follow" else None
    ident = p.id
    while p.state != "finished":
        assert monotonic() - start < 30
        if method == "poll":
            sleep(0.1)
        p = client.processes.get(
            ident, wait_seconds=None if method == "poll" else 1, include_output=inline
        )
    done = monotonic()
    wall = time.time()
    assert (
        p.request_id == req.request_id
        and p.id == ident
        and p.outcome == "exited"
        and p.exit_code == 0
        and not p.stop
    )
    assert p.stderr.size == 0 and p.stdout.size == len(expected)
    if task:
        task.result(timeout=30)
    elif inline and p.stdout.data is not None:
        assert not p.stdout.more
        append(p.stdout.data)
    else:
        with client.processes.stdout(p.id) as stream:
            for chunk in stream:
                append(chunk)
    assert data == expected
    end = monotonic()
    assert end - start < 30
    return dict(
        first=first - start,
        done=done - start,
        end=end - start,
        lag=wall - datetime.fromisoformat(p.finished_at).timestamp(),
        terminal=terminal,
        bytes=len(data),
        lane=lane,
    )


def matrix():
    with ThreadPoolExecutor(2) as workers, ThreadPoolExecutor(2) as readers:
        for kind in ("short", "quiet", "noisy"):
            methods = ["poll", "wait", "follow"]
            if kind == "short":
                methods += ["getinline", "inline"]
            n = 2 if kind == "noisy" else 1
            for rep in range(2 if kind == "quiet" else 4):
                for warm in [False, True] if rep % 2 == 0 else [True, False]:
                    for method in methods[:: 1 if rep % 2 == 0 else -1]:
                        with ExitStack() as stack:
                            clients = [
                                stack.enter_context(Client(**options)) for _ in range(n)
                            ]
                            if warm:
                                for c in clients:
                                    assert c.inspect().instance_id == instance
                            gate = Barrier(n)
                            before = snapshot()
                            jobs = [
                                workers.submit(
                                    run, c, kind, str(i), method, gate, readers
                                )
                                for i, c in enumerate(clients)
                            ]
                            rows = [job.result() for job in jobs]
                            delta = emit(
                                before,
                                kind=kind,
                                method=method,
                                rep=rep,
                                warm=warm,
                                rows=rows,
                            )
                            if method == "inline":
                                assert delta["calls"] == 1 and rows[0]["terminal"]
            print(delay, kind, "passed")


def bursts():
    """Reuse one client across five successive commands, starting cold."""
    methods = ["poll", "wait", "follow", "getinline", "inline"]
    with ThreadPoolExecutor(1) as readers:
        for rep in range(4):
            for method in methods[:: 1 if rep % 2 == 0 else -1]:
                with Client(**options) as c:
                    before = snapshot()
                    rows = []
                    start = monotonic()
                    for i in range(5):
                        previous = totals.copy()
                        row = run(c, "short", str(i), method, Barrier(1), readers)
                        row.update({k: v - previous[k] for k, v in totals.items()})
                        if method == "inline":
                            assert row["terminal"] and row["calls"] == 1
                        rows.append(row)
                    elapsed = monotonic() - start
                    emit(
                        before,
                        kind="burst",
                        method=method,
                        rep=rep,
                        rows=rows,
                        seconds=elapsed,
                    )


def scans():
    for rep in range(4):
        for limit in [100, 1000] if rep % 2 == 0 else [1000, 100]:
            with Client(**options) as c:
                before = snapshot()
                start = monotonic()
                info = c.inspect()
                assert info.request_index_complete and info.instance_id == instance
                after = None
                matches = []
                seen = 0
                while True:
                    page = c.processes.list(limit=limit, after=after)
                    for item in page.processes:
                        seen += 1
                        if item.request_id == target.request_id:
                            assert (
                                item.argv == target.argv
                                and item.timeout_seconds == target.timeout_seconds
                            )
                            matches.append((seen, item.id))
                    after = page.next
                    if not after:
                        break
                duration = monotonic() - start
                assert seen == 5002 and matches == [(5002, target.id)]
                delta = emit(
                    before, kind="scan", limit=limit, rep=rep, seconds=duration
                )
                assert delta["calls"] == (52 if limit == 100 else 7)
    print(delay, "scans passed")


def shape(action):
    # Recheck the namespace with privileges immediately before changing loopback.
    subprocess.run(
        [
            "sudo",
            "bash",
            "-ec",
            'test "$(readlink /proc/self/ns/net)" != "$(readlink /proc/1/ns/net)"; exec tc qdisc "$@"',
            "--",
            action,
            "dev",
            "lo",
            "root",
            *(["netem", "delay", "10ms"] if action == "add" else []),
        ],
        check=True,
    )


sys.addaudithook(audit)
ssl.SSLSocket.send, ssl.SSLSocket.recv_into, HTTPSConnectionPool.urlopen = (
    sent,
    received,
    call,
)
d = Path(sys.argv[1]).resolve()
assert Path(sys.prefix) == d / "env"
burst = "--burst" in sys.argv
if not burst:
    subprocess.run([d / "seed.exe", d / "state/processes"], check=True)
with ExitStack() as stack, (d / "rows.jsonl").open("x") as out:
    addr, keys, pid = local(stack, d)
    options = dict(
        origin="https://" + addr,
        ca=keys / "agent-ca.crt",
        cert=keys / "client.crt",
        key=keys / "client.key",
        read_timeout=15,
        connect_timeout=4,
    )
    with Client(**options) as setup:
        info = setup.inspect()
        instance = info.instance_id
        assert instance and info.request_index_complete
        assert (
            info.process_containment
            == {"linux": "cgroup", "win32": "job_object", "darwin": "process_group"}[
                sys.platform
            ]
        )
        if not burst:
            for _ in range(2):
                target = setup.processes.start(command("short", "0"), wait_seconds=5)
                assert target.exit_code == 0
    if not burst:
        delay = 0
        scans()
        if sys.platform == "linux":
            shape("add")
            delay = 10
            scans()
            shape("del")
    for delay in [0, 10] if sys.platform == "linux" else [0]:
        if delay:
            shape("add")
        with Client(**options) as c:
            c.inspect()
            start = monotonic()
            for _ in range(10):
                assert c.inspect().instance_id == instance
            avg = (monotonic() - start) / 10
            assert not delay or avg >= 0.018
            out.write(
                json.dumps(dict(kind="calibration", delay=delay, seconds=avg)) + "\n"
            )
        if burst:
            bursts()
        else:
            matrix()
