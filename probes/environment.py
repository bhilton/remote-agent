"""Disposable Linux agent probes. Use a fresh temporary working directory."""

import errno
import http.client
import json
import os
import select
import subprocess
import sys
import time
from contextlib import contextmanager
from pathlib import Path


def until(check, seconds=10):
    """Wait for a positive observation within a fixed budget."""
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if value := check():
            return value
        time.sleep(0.01)
    raise TimeoutError(check)


def call(address, path, body=None):
    """Observe HTTP status and payload without retries."""
    conn = http.client.HTTPConnection(address, timeout=12)
    try:
        conn.request(
            "GET" if body is None else "POST",
            "/v1/" + path,
            None if body is None else json.dumps(body),
            {"Content-Type": "application/json"},
        )
        res = conn.getresponse()
        return res.status, json.loads(res.read())
    finally:
        conn.close()


@contextmanager
def serve(mode, state):
    """Start the actual binary with explicit containment on loopback."""
    cfg = Path(mode + ".json")
    cfg.write_text(
        json.dumps(
            dict(
                listen="127.0.0.1:0",
                state_dir=str(state.absolute()),
                processes=dict(containment=mode),
            )
        )
    )
    proc = subprocess.Popen(
        [os.environ.get("AGENT", "/agent"), "serve", "--dev", "--config", str(cfg)]
    )
    try:
        record = state / "agent/listen.json"
        until(record.exists)
        meta = json.loads(record.read_text())
        addr = meta["address"]
        status, info = call(addr, "agent")
        assert (
            meta["pid"] == proc.pid
            and status == 200
            and info["started_at"] == meta["started_at"]
        )
        assert info["process_containment"] == mode
        available = info["process_containment_available"]
        print(mode, "available", available, flush=True)

        def start(argv, limit=10):
            return call(
                addr,
                "processes",
                dict(
                    argv=argv,
                    timeout_seconds=limit,
                    grace_seconds=0,
                    expected_instance_id=info["instance_id"],
                ),
            )

        yield addr, available, start
    finally:
        proc.terminate()
        proc.wait(5)


def sample():
    """Compare the first finished snapshot with fresh lookups of the same ID."""
    pending, delays = 0, []
    with serve("cgroup", Path("samples")) as (addr, ok, start):
        assert ok
        for _ in range(100):
            code, p = start(["/bin/true"])
            assert code == 201
            path = "processes/" + p["id"]
            if p["state"] != "finished":
                code, p = call(addr, path + "?wait=finished&timeout=5")
                assert code == 200
            assert p["outcome"] == "exited" and p["exit_code"] == 0
            if p["cleanup"] == "unconfirmed":
                pending += 1
                before = time.monotonic()

                def confirmed(path=path):
                    code, item = call(addr, path)
                    assert (
                        code == 200
                        and item["outcome"] == "exited"
                        and item["exit_code"] == 0
                    )
                    return item["cleanup"] == "confirmed"

                until(confirmed)
                delays.append(round((time.monotonic() - before) * 1000, 2))
            else:
                assert p["cleanup"] == "confirmed"
    print("100 commands, initially pending", pending, "observed resolution ms", delays)


def write_output():
    """Fill only a verified tiny state volume via bounded stdout writes."""
    until(Path("go").exists)
    try:
        for _ in range(128):
            assert os.write(1, bytes(65536)) == 65536
    except OSError as error:
        assert error.errno == errno.ENOSPC
    except AssertionError:
        assert os.statvfs("/state").f_bavail == 0
    else:
        raise RuntimeError("did not exhaust state")
    Path("full").write_text(str(os.getpid()))
    time.sleep(30)


def disk():
    """Observe stop publication and deadline enforcement with no free pages."""
    state = Path("/state")
    fs = os.statvfs(state)
    assert fs.f_blocks * fs.f_frsize == 4 * 1024 * 1024 and not list(state.iterdir())
    reserve = state / "reserve"
    reserve.write_bytes(bytes(524288))
    with serve("process_group", state) as (addr, ok, start):
        code, item = start([sys.executable, __file__, "writer"], 5)
        assert ok and code == 201
        path = "processes/" + item["id"]
        until(lambda: call(addr, path)[1]["state"] == "running")
        Path("go").touch()
        until(lambda: Path("full").exists() and Path("full").stat().st_size)
        fd = os.pidfd_open(int(Path("full").read_text()))
        assert not select.select([fd], [], [], 0)[0] and os.statvfs(state).f_bavail == 0
        code, reply = call(addr, path + "/stop", {})
        print("client stop", code, reply.get("error", {}).get("code"))
        gone = bool(select.select([fd], [], [], 9)[0])
        os.close(fd)
        print(
            "writer gone before restoring space",
            gone,
            "free blocks",
            os.statvfs(state).f_bavail,
        )
        for stage in ("full", "restored"):
            if stage == "restored":
                reserve.unlink()
            code, p = call(addr, path + "?wait=finished&timeout=2")
            print(
                stage,
                code,
                {k: p.get(k) for k in ("state", "outcome", "stop", "error")},
            )
        assert gone


def pod():
    """Contrast selected policies and expose an independently advancing counter."""
    print(
        next(
            s
            for s in Path("/proc/self/mountinfo").read_text().splitlines()
            if " /sys/fs/cgroup " in s
        )
    )
    with serve("cgroup", Path("strict")) as (_addr, ok, start):
        code, item = start(["/bin/true"])
        print("strict admission", code, item.get("error", {}).get("code"), flush=True)
        if not ok:
            assert code == 503 and item["error"]["code"] == "containment_unavailable"
        else:
            assert code == 201
    with serve("process_group", Path("portable")) as (_addr, ok, start):
        code, item = start([sys.executable, __file__, "beat"], 240)
        assert ok and code == 201
        until(lambda: Path("count").exists())
        Path("ready").touch()
        print("portable started", item["id"], flush=True)
        until(Path("done").exists, 200)


def beat():
    """Publish progress independently of agent status."""
    for i in range(2400):
        Path("next").write_text(str(i))
        os.replace("next", "count")
        time.sleep(0.1)


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Requires enabled assertions")
    {"pod": pod, "beat": beat, "disk": disk, "writer": write_output, "sample": sample}[
        sys.argv[1]
    ]()
