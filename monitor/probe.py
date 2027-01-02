"""Check foreground, monitor and CSV outcomes separately over public APIs."""

from contextlib import ExitStack
import json
from pathlib import Path, PurePosixPath
import subprocess
import sys
from time import monotonic, sleep
from remote_agent import AgentError, Client, StartRequest, new_request_id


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


def classify(data):
    """Require a contiguous sample sequence and exactly one matching trailer."""
    head, *rows = data.splitlines(keepends=True)
    assert head == b"kind,count\n"
    n = 0
    while rows and rows[0] == f"sample,{n + 1}\n".encode():
        rows.pop(0)
        n += 1
    assert n >= 2
    if not rows:
        return "missing"
    if rows == [f"final,{n}".encode()]:
        return "unterminated"
    if rows == [f"final,{n}\n".encode()]:
        return "complete"
    raise ValueError(rows)


def trial(c, info, base, python, mode):
    """Stop just the monitor after an independently failed shell command."""
    root = base / new_request_id()
    c.files.mkdir(str(root), exclusive=True)
    c.files.write(str(root / "fixture.py"), Path("monitor/fixture.py").read_bytes())
    windows = info.os == "windows"

    def read(name):
        with c.files.read(str(root / name)) as src:
            return b"".join(src)

    def publish(name, data=b""):
        c.files.write(str(root / name), data)

    def start(role):
        cmd = dict(argv=(python, "fixture.py", role))
        if role == "foreground":
            cmd = dict(script="@exit /b 17\r\n" if windows else "exit 17\n")
        req = StartRequest(
            expected_instance_id=info.instance_id,
            request_id=new_request_id(),
            cwd=str(root),
            timeout_seconds=30,
            grace_seconds=4 if mode in ("graceful", "omitted") else 1,
            **cmd,
        )
        return c.processes.start(req)

    def finish(p):
        result = c.processes.wait(p.id, timeout_seconds=10)
        assert result.state == "finished" and result.request_id == p.request_id
        if not windows:

            def confirmed():
                final = c.processes.get(p.id)
                assert (final.request_id, final.outcome, final.exit_code) == (
                    p.request_id,
                    result.outcome,
                    result.exit_code,
                )
                return final if final.cleanup == "confirmed" else None

            return wait(confirmed)
        return result

    def challenge(name):
        token = new_request_id().encode()
        publish(name, token)
        reply = wait(lambda: read(name + ".reply"))
        assert reply.startswith(token + b":")
        return reply[len(token) + 1 :]

    writer = start(mode)
    wait(lambda: c.files.stat(str(root / "ready")))
    sibling = start("witness")
    assert challenge("before") == b"busy"
    fore = finish(start("foreground"))
    assert (fore.outcome, fore.exit_code, fore.stop) == ("exited", 17, None)
    assert c.processes.get(writer.id).state == "running"
    ack = c.processes.stop(writer.id)
    assert ack.stop.reason == "client"
    if mode == "graceful":
        wait(lambda: c.files.stat(str(root / "notified")))
        assert classify(read("samples.csv")) == "missing"
        publish("release")
    ended = finish(writer)
    assert ended.outcome == "stopped" and ended.stop.reason == "client"
    assert c.files.stat(str(root / "notified"))
    data = read("samples.csv")
    assert challenge("after") == b"free:" + data
    fresh = c.processes.get(sibling.id)
    assert fresh.state == "running" and fresh.stop is None
    publish("finish")
    peer = finish(sibling)
    assert (peer.outcome, peer.exit_code, peer.stop) == ("exited", 0, None)
    expected = {
        "graceful": "complete",
        "omitted": "missing",
        "prefix": "missing",
        "torn": "unterminated",
        "final_hang": "complete",
    }
    status = classify(data)
    assert status == expected[mode]
    forced = mode in ("prefix", "torn", "final_hang")
    assert ended.stop.forced == forced and ended.exit_code == (None if forced else 0)
    return dict(
        os=info.os,
        arch=info.arch,
        containment=info.process_containment,
        mode=mode,
        foreground=fore.exit_code,
        ack=ack.state,
        outcome=ended.outcome,
        forced=ended.stop.forced,
        exit=ended.exit_code,
        cleanup=ended.cleanup,
        sibling=peer.exit_code,
        lock="free",
        status=status,
        csv=data.decode("ascii"),
    )


with ExitStack() as stack:
    d = Path(sys.argv[1]).resolve()
    if len(sys.argv) > 2:
        address, keys, ca, base, python = (
            "127.0.0.1:29486",
            d,
            d / "ca.crt",
            PurePosixPath("/tmp/monitor"),
            "/usr/bin/python3",
        )
    else:
        address, keys, ca, base, python = local(stack, d)
    with Client(
        "https://" + address,
        ca=ca,
        cert=keys / "client.crt",
        key=keys / "client.key",
        connect_timeout=3,
        read_timeout=15,
    ) as c:
        info = c.inspect()
        assert (
            info.process_containment in ("job_object", "cgroup")
            and info.process_containment_available
        )
        with (d / "rows.jsonl").open("x") as out:
            for _ in range(3):
                for mode in ("graceful", "omitted", "prefix", "torn", "final_hang"):
                    print(
                        json.dumps(trial(c, info, base, python, mode)),
                        file=out,
                        flush=True,
                    )
