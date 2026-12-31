"""Exercise cgroup cleanup on an isolated 32 MiB ext4 image. See run.sh."""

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
import urllib.request
from pathlib import Path

here = Path(__file__).resolve().parent
root = Path(sys.argv[1])
case, resource = sys.argv[2:]
vol = root / "volume"
state = vol / "state"
page = os.sysconf("SC_PAGE_SIZE")


def wait(test, label, seconds=12):
    """Poll a bounded observation outside the agent."""
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if value := test():
            return value
        time.sleep(0.025)
    raise TimeoutError(label)


def live(fd):
    """Check the original process through its pidfd."""
    return not select.select([fd], [], [], 0)[0]


def workload():
    """Keep a child alive while the gated command exhausts its isolated volume."""
    if not os.fork():
        (root / "child").write_text(str(os.getpid()))
        while not (root / "release").exists():
            time.sleep(0.05)
        os._exit(0)
    (root / "pids").write_text(f"{os.getpid()} {os.getppid()}")
    wait((root / "fill").exists, "fill")
    try:
        if resource == "blocks":
            for _ in range(1024):
                os.write(1, b"x" * 65536)
        else:
            for n in range(256):
                (vol / f"i{n}").touch()
    except OSError as exc:
        if exc.errno != errno.ENOSPC:
            raise
        (root / "first").write_text(str(capacity()))
        with (vol / "tail").open("ab", buffering=0) as tail:
            for _ in range(512):
                try:
                    tail.write(b"t" * page)
                except OSError as exc:
                    if exc.errno != errno.ENOSPC:
                        raise
                    break
        (root / "full").touch()
    else:
        raise RuntimeError("failed to reach capacity")
    while not (root / "exit").exists():
        time.sleep(0.05)


def capacity():
    """Return blocks and inodes available to the test account."""
    v = os.statvfs(vol)
    return v.f_bavail, v.f_favail


def run(stack):
    """Check the mount and observe one case under the delegated unit."""
    v = os.statvfs(vol)
    assert __debug__ and os.geteuid() and vol.is_mount() and vol.resolve() == vol
    assert 0 < v.f_blocks * v.f_frsize <= 33554432 and v.f_frsize == page
    assert {entry.name for entry in vol.iterdir()} == {"lost+found"}
    (vol / "tail").touch()
    reserve = vol / "reserve"
    reserve.write_bytes(b"x" * 524288)
    for i in range(16):
        (vol / f"pad{i}").write_bytes(b"x" * page)
    config = root / "config.json"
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
        subprocess.Popen(
            [here / "agent", "serve", "--dev", "--config", config], stderr=sys.stderr
        )
    )
    stack.callback(agent.terminate)
    listen = state / "agent/listen.json"
    wait(listen.exists, "agent")
    url = "http://" + json.loads(listen.read_text())["address"] + "/v1/"

    def api(path, data=None, method=None):
        req = urllib.request.Request(
            url + path,
            data=json.dumps(data).encode() if data is not None else None,
            method=method,
            headers={"Content-Type": "application/json"},
        )
        try:
            resp = urllib.request.urlopen(req, timeout=3)
        except urllib.error.HTTPError as exc:
            resp = exc
        with resp:
            body = resp.read()
            return resp.status, json.loads(body) if body else {}

    info = api("agent")[1]
    assert info["process_containment_available"] and info["process_cleanup_ready"]

    def submit(name):
        args = (
            [
                sys.executable,
                "-B",
                str(here / "probe.py"),
                str(root),
                "worker",
                resource,
            ]
            if name == "work"
            else ["/usr/bin/touch", str(root / name)]
        )
        return api(
            "processes",
            dict(
                request_id=name,
                expected_instance_id=info["instance_id"],
                argv=args,
                timeout_seconds=4,
                grace_seconds=0,
                leftover_children="keep" if case == "keep" else "stop",
            ),
        )

    status, p = submit("work")
    assert status == 201, p
    id = p["id"]
    path = "processes/" + id
    record = state / "processes" / id
    owner = state / "cgroups" / (id + ".json")
    wait(
        lambda: (
            (root / "child").exists()
            and (root / "pids").exists()
            and api(path)[1].get("state") == "running"
        ),
        "running",
    )
    pid, runner = map(int, (root / "pids").read_text().split())
    child = int((root / "child").read_text())

    def fd(n):
        f = os.pidfd_open(n)
        stack.callback(os.close, f)
        return f

    parentfd, childfd, runnerfd = map(fd, [pid, child, runner])
    assert Path(f"/proc/{runner}/exe").samefile(here / "agent")

    def group(n):
        return (
            Path("/sys/fs/cgroup") / Path(f"/proc/{n}/cgroup").read_text().strip()[4:]
        )

    cg = group(pid)
    assert cg.name == "command-" + id and group(child) == cg and group(runner) != cg
    assert json.loads(owner.read_text())["group_inode"] == cg.stat().st_ino

    def brief(answer):
        status, body = answer
        return [
            status,
            body.get("error", {}).get("code")
            or body.get("outcome")
            or body.get("state"),
        ]

    def report(phase):
        code, proc = api(path)
        status, a = api("agent")
        assert status == 200
        o = json.loads(owner.read_text()) if owner.exists() else {}
        row = dict(
            case=case,
            resource=resource,
            phase=phase,
            elapsed=round(time.monotonic() - started, 3),
            capacity=capacity(),
            live=[live(f) for f in (runnerfd, parentfd, childfd)],
            population=(cg / "cgroup.events").read_text().splitlines()[0]
            if cg.exists()
            else None,
            get=brief((code, proc)),
            cleanup=proc.get("cleanup"),
            marker=[f.name for f in record.glob("cgroup.*")],
            verdict=(record / "verdict.json").exists(),
            owner=o.get("state"),
            force=o.get("force"),
            ready=a["process_cleanup_ready"],
            exit=proc.get("exit_code"),
            forced=(proc.get("stop") or {}).get("forced"),
            reason=proc.get("interrupt_reason"),
        )
        print(json.dumps(row), flush=True)
        return row

    assert live(runnerfd) and live(parentfd) and live(childfd)
    started = time.monotonic()
    (root / "fill").touch()
    wait((root / "full").exists, "full")
    assert live(childfd)
    print("initial", (root / "first").read_text(), flush=True)
    print(
        "full",
        case,
        resource,
        capacity(),
        (record / "stdout.log").stat().st_size,
        flush=True,
    )
    if case == "deadline":
        print("stop", brief(api(path + "/stop", method="POST")), flush=True)
    elif case == "keep":
        (root / "exit").touch()
    else:
        signal.pidfd_send_signal(runnerfd, signal.SIGKILL)
    wait(lambda: not live(runnerfd), "runner exit")
    time.sleep(0.45)
    initial = report("full")
    if case == "deadline":
        assert initial["get"] == [200, "timed_out"] and initial["forced"]
        assert initial["cleanup"] == "confirmed" and not any(initial["live"])
    if case != "deadline" and not initial["ready"]:
        print(
            "fresh",
            brief(submit("refused")),
            "repeat",
            brief(submit("work")),
            flush=True,
        )
        if case == "keep":
            print("delete", brief(api(path, method="DELETE")), flush=True)
        if case == "loss":
            (vol / "pad0").unlink()
            time.sleep(4.25)
            report("one")
    reserve.unlink()
    for f in vol.glob("pad*"):
        f.unlink()
    # No API requests between relief and publication.
    terminal = "released" if case == "keep" else "confirmed"
    wait((record / ("cgroup." + terminal)).exists, terminal, 20)
    row = report("restored")
    assert row["ready"] and row["cleanup"] == terminal
    assert row["live"] == [False, False, case == "keep"]
    assert not (root / "refused").exists()
    code, fresh = submit("fresh")
    assert code == 201, fresh
    wait(lambda: api("processes/" + fresh["id"])[1].get("state") == "finished", "fresh")
    assert (root / "fresh").exists()
    if case == "keep":
        (root / "release").touch()
        wait(lambda: not live(childfd), "release")
    print("ok", case, resource, flush=True)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("requires assertions")
    if case == "worker":
        workload()
    else:
        assert case in ("keep", "deadline", "loss") and resource in ("blocks",)
        with contextlib.ExitStack() as stack:
            run(stack)
