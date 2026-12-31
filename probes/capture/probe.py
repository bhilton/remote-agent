"""Compare control writes and recovery under bounded synthetic output pressure."""

import contextlib
import errno
import json
import os
import select
import signal
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

here = Path(__file__).resolve().parent
root = Path(sys.argv[1])
case, mode = sys.argv[2:]
control, bulk = root / "statefs", root / "bulk"
state = control / "state"
block = b"x" * 65536
modes = (
    "direct",
    "same",
    "isolated",
    "stderr",
    "discard",
    "summary",
    "bounded",
    "retained",
)


def wait(test, label, seconds=10):
    """Wait for a bounded observation."""
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if value := test():
            return value
        time.sleep(0.02)
    raise TimeoutError(label)


def free(path):
    """Return the capacity seen by this account."""
    v = os.statvfs(path)
    return v.f_bavail * v.f_frsize


def write(fd, count):
    """Count successful writes including any partial block before ENOSPC."""
    written = 0
    try:
        while written < count:
            n = os.write(fd, block[: min(count - written, len(block))])
            assert n > 0
            written += n
    except OSError as exc:
        if exc.errno != errno.ENOSPC:
            raise
    return written


def worker():
    """Run one gated workload with a descendant holding both inherited streams."""
    if not os.fork():
        (root / "child").write_text(str(os.getpid()))
        while not (root / "release").exists():
            time.sleep(0.05)
        os._exit(0)
    (root / "pids").write_text(f"{os.getpid()} {os.getppid()}")
    wait((root / "fill").exists, "fill")
    intended = 8 * 1024 * 1024
    if mode in ("same", "isolated", "stderr", "summary"):
        target = control if mode == "same" else bulk
        with (target / "work.log").open("xb", buffering=0) as log:
            n = write(log.fileno(), intended)
    else:
        n = write(1, 524288 if mode in ("bounded", "retained") else intended)
    other = write(2, intended) if mode == "stderr" else 0
    if mode in ("bounded", "retained", "summary"):
        message = (
            f"intended={intended} written={n} incomplete={n < intended}\n".encode()
        )
        try:
            os.write(2, message)
        except OSError as exc:
            if exc.errno != errno.ENOSPC:
                raise
    (root / "counts").write_text(f"{n} {other}")
    (root / "filled").touch()
    while not (root / "exit").exists():
        time.sleep(0.05)


def keeper():
    """Keep the original stream open after the command exits."""
    if os.fork():
        wait((root / "kept").exists, "helper start")
        return
    (root / "kept").write_text(str(os.getpid()))
    wait((root / "fill").exists, "after deletion")
    if mode == "isolated":
        with (bulk / "work.log").open("xb", buffering=0) as f:
            n = write(f.fileno(), 8388608)
    else:
        n = write(1, 8388608)
    (root / "counts").write_text(str(n))
    (root / "filled").touch()
    wait((root / "release").exists, "release")
    os._exit(0)


def after_delete(stack, api, instance, capture):
    """Observe a live helper through unlink and independent capacity checks."""
    assert mode in ("direct", "isolated", "discard")
    code, p = api(
        "processes",
        dict(
            request_id="kept",
            expected_instance_id=instance,
            timeout_seconds=5,
            leftover_children="keep",
            capture=capture,
            argv=[
                sys.executable,
                "-B",
                str(here / "probe.py"),
                str(root),
                "keeper",
                mode,
            ],
        ),
    )
    assert code == 201, p
    record = state / "processes" / p["id"]
    path = "processes/" + p["id"]
    wait((record / "cgroup.released").exists, "release")
    assert api(path)[1]["cleanup"] == "released"
    child = int((root / "kept").read_text())
    pin = os.pidfd_open(child)
    stack.callback(os.close, pin)
    out = Path(f"/proc/{child}/fd/1")
    if mode == "direct":
        assert out.samefile(record / "stdout.log")
    assert api(path, method="DELETE")[0] == 204
    assert api(path)[0] == 404 and not record.exists()
    if mode == "direct":
        assert out.stat().st_nlink == 0
    before = free(control)
    (root / "fill").touch()
    wait((root / "filled").exists, "late writes")
    assert not select.select([pin], [], [], 0)[0]
    result = dict(
        mode=mode,
        case="keep",
        before=before,
        after=free(control),
        bulk=free(bulk),
        written=int((root / "counts").read_text()),
        ready=api("agent")[1]["process_cleanup_ready"],
    )
    code, reply = api(
        "processes",
        dict(
            request_id="later",
            expected_instance_id=instance,
            argv=["/usr/bin/touch", str(root / "later")],
            timeout_seconds=5,
        ),
    )
    result["fresh"] = [code, reply.get("error", {}).get("code")]
    if code == 201:
        wait((root / "later").exists, "fresh command")
    (root / "release").touch()
    assert select.select([pin], [], [], 8)[0]
    result["closed"] = free(control)
    print(json.dumps(result), flush=True)
    print("ok", case, mode, flush=True)


def nested(index):
    """Launch a tool that writes one MiB per stream, then stay available for stop."""
    (root / f"ready{index}").touch()
    wait((root / "go").exists, "paired start")
    args = [sys.executable, "-B", __file__, root, "tool", mode]
    if mode == "isolated":
        with (bulk / f"tool{index}").open("xb", buffering=0) as log:
            subprocess.run(args, stdout=log, stderr=log, check=True)
    else:
        subprocess.run(args, check=True)
    (root / f"done{index}").touch()
    time.sleep(15)


def pair(api, start):
    """Check independent space observations before two concurrent command bursts."""
    assert mode in ("direct", "isolated")
    location = control if mode == "direct" else bulk
    ids = []
    for i in range(2):
        ids.append(
            start(
                f"work{i}",
                [sys.executable, "-B", __file__, str(root), f"nested{i}", mode],
                {} if mode == "direct" else dict(stdout="discard", stderr="discard"),
            )
        )
        wait((root / f"ready{i}").exists, "ready")
    before = []
    for _ in ids:
        code, space = api(
            "files/space?" + urllib.parse.urlencode(dict(path=str(location)))
        )
        assert code == 200, space
        before.append(space["available_bytes"])
    assert min(before) >= 2097152
    (root / "go").touch()
    for i in range(2):
        wait((root / f"done{i}").exists, "tool")
    sizes = []
    for i, pid in enumerate(ids):
        if mode == "direct":
            sizes.append(
                sum(
                    (state / "processes" / pid / n).stat().st_size
                    for n in ["stdout.log", "stderr.log"]
                )
            )
        else:
            sizes.append((bulk / f"tool{i}").stat().st_size)
    snapshot = dict(
        case="pair",
        mode=mode,
        before=before,
        sizes=sizes,
        control=free(control),
        bulk=free(bulk),
    )
    stops = [api("processes/" + pid + "/stop", method="POST") for pid in ids]
    snapshot["stops"] = [[c, b.get("error", {}).get("code")] for c, b in stops]
    for pid in ids:
        wait((state / "processes" / pid / "cgroup.confirmed").exists, "drain")
    snapshot["outcomes"] = [api("processes/" + pid)[1]["outcome"] for pid in ids]
    print(json.dumps(snapshot), flush=True)
    print("ok", case, mode, flush=True)


def trial(stack):
    """Measure a client stop, loss of the runner or voluntary exit."""
    for target in (control, bulk):
        assert (
            target.is_mount()
            and target.resolve() == target
            and not any(target.iterdir())
        )
        assert free(target) == 4194304
    assert control.stat().st_dev != bulk.stat().st_dev
    reserve = control / "reserve"
    reserve.write_bytes(b"r" * 262144)
    config = root / "config"
    config.write_text(
        json.dumps(
            dict(
                listen="127.0.0.1:0",
                state_dir=str(state),
                processes=dict(containment="cgroup"),
            )
        )
    )
    agent = stack.enter_context(
        subprocess.Popen([here / "agent", "serve", "--dev", "--config", config])
    )
    stack.callback(agent.terminate)
    listen = state / "agent/listen.json"
    wait(listen.exists, "listen")
    url = "http://" + json.loads(listen.read_text())["address"] + "/v1/"

    def api(path, body=None, method=None):
        req = urllib.request.Request(
            url + path,
            data=json.dumps(body).encode() if body else None,
            headers={"Content-Type": "application/json"},
            method=method,
        )
        try:
            resp = urllib.request.urlopen(req, timeout=3)
        except urllib.error.HTTPError as exc:
            resp = exc
        with resp:
            raw = resp.read()
            return resp.status, json.loads(raw) if raw else {}

    info = api("agent")[1]
    assert info["process_containment_available"] and info["process_cleanup_ready"]

    def start(name, args, capture):
        status, proc = api(
            "processes",
            dict(
                request_id=name,
                expected_instance_id=info["instance_id"],
                timeout_seconds=5,
                grace_seconds=0,
                argv=args,
                capture=capture,
            ),
        )
        assert status == 201, proc
        return proc["id"]

    if case == "pair":
        return pair(api, start)
    if mode == "retained":
        for i in range(7):
            rid = start(f"prev{i}", ["/usr/bin/head", "-c", "524288", "/dev/zero"], {})
            wait((state / "processes" / rid / "cgroup.confirmed").exists, "prior")
            assert (state / "processes" / rid / "stdout.log").stat().st_size == 524288
    capture = {}
    if mode in ("same", "isolated", "discard"):
        capture = dict(stdout="discard", stderr="discard")
    if mode in ("stderr", "summary"):
        capture = dict(stdout="discard")
    if case == "keep":
        return after_delete(stack, api, info["instance_id"], capture)
    pid = start(
        "work",
        [sys.executable, "-B", str(here / "probe.py"), str(root), "worker", mode],
        capture,
    )
    path = "processes/" + pid
    record = state / "processes" / pid
    wait(
        lambda: (
            (root / "pids").exists()
            and (root / "child").exists()
            and api(path)[1].get("state") == "running"
        ),
        "workload",
    )
    parent, runner = map(int, (root / "pids").read_text().split())
    child = int((root / "child").read_text())

    def pin(n):
        fd = os.pidfd_open(n)
        stack.callback(os.close, fd)
        return fd

    fds = list(map(pin, (runner, parent, child)))

    def live():
        return [not select.select([fd], [], [], 0)[0] for fd in fds]

    assert Path(f"/proc/{runner}/exe").samefile(here / "agent")
    for n in (parent, child):
        assert Path(f"/proc/{n}/cgroup").read_text().strip().endswith("/command-" + pid)
    assert live() == [True] * 3
    before = free(control)
    (root / "fill").touch()
    wait((root / "filled").exists, "fill")

    def size(p):
        return p.stat().st_size if p.exists() else None

    row = dict(
        mode=mode,
        case=case,
        before=before,
        after=free(control),
        bulk=free(bulk),
        counts=(root / "counts").read_text(),
        stdout=size(record / "stdout.log"),
        stderr=size(record / "stderr.log"),
        log=size((control if mode == "same" else bulk) / "work.log"),
    )
    if mode in ("bounded", "retained", "summary"):
        row["summary"] = (record / "stderr.log").read_text().strip()
    assert live() == [True] * 3
    assert (
        row["after"] == 0
        if mode in ("direct", "same", "stderr", "retained")
        else row["after"] > 0
    )
    if case == "stop":
        code, reply = api(path + "/stop", method="POST")
        row["stop"] = [code, reply.get("error", {}).get("code")]
    elif case == "loss":
        signal.pidfd_send_signal(fds[0], signal.SIGKILL)
    else:
        (root / "release").touch()
        (root / "exit").touch()
    if case == "loss" and not row["after"]:
        wait(lambda: not live()[0], "runner")
        time.sleep(0.45)
    else:
        wait((record / "cgroup.confirmed").exists, "drain")
    code, reply = api(path)
    row.update(
        get=[code, reply.get("outcome") or reply.get("error", {}).get("code")],
        cleanup=reply.get("cleanup"),
        exit=reply.get("exit_code"),
        live=live(),
        ready=api("agent")[1]["process_cleanup_ready"],
    )
    print(json.dumps(row), flush=True)
    reserve.unlink()
    wait((record / "cgroup.confirmed").exists, "recovery")
    final = api(path)[1]
    assert (
        final["cleanup"] == "confirmed"
        and not any(live())
        and api("agent")[1]["process_cleanup_ready"]
    )
    assert (
        final["outcome"]
        == {
            "loss": "interrupted",
            "stop": "stopped" if row["after"] else "timed_out",
            "exit": "exited",
        }[case]
    ), final
    if case == "exit":
        assert final["exit_code"] == 0
    assert api(path, method="DELETE")[0] in (200, 204)
    if row["log"] is not None:
        assert size((control if mode == "same" else bulk) / "work.log") == row["log"]
    print("ok", case, mode, flush=True)


if __name__ == "__main__":
    if not __debug__ or not os.geteuid():
        raise RuntimeError("use an ordinary account and enable assertions")
    assert mode in modes
    if case == "tool":
        write(1, 1048576)
        write(2, 1048576)
    elif case in ("nested0", "nested1"):
        nested(case[-1])
    elif case == "keeper":
        keeper()
    elif case == "worker":
        worker()
    else:
        assert case in ("stop", "loss", "exit", "keep", "pair")
        with contextlib.ExitStack() as stack:
            trial(stack)
