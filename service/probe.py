"""Recover one server after its host client exits."""

from contextlib import ExitStack
import json
from pathlib import Path, PurePosixPath
import subprocess
import sys
from time import monotonic, sleep
from remote_agent import AgentError, Client, StartRequest, new_request_id
from worker import query, port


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


def trial(c, connection, info, base, python, case):
    """Keep the immutable submission in a living parent and fence recovery."""
    root = base / new_request_id()
    c.files.mkdir(str(root), exclusive=True)
    c.files.write(str(root / "server.py"), Path("service/server.py").read_bytes())

    def command(role):
        key = new_request_id()
        return dict(
            request_id=key,
            argv=[python, "server.py", role, key],
            cwd=str(root),
            expected_instance_id=info.instance_id,
            grace_seconds=3,
        )

    request = command("early" if case == "early" else "target")
    req = StartRequest(**request)
    peer_req = StartRequest(**command("peer"))
    peer = c.processes.start(peer_req)
    other = port(c, str(root), "peer")
    assert query(other, peer_req.request_id) == "ready"
    assert query(other, req.request_id) == "wrong_identity"
    note = d / req.request_id

    def helper(mode, known=None):
        data = dict(
            mode=mode,
            case=case,
            known=known,
            connection=connection,
            request=request,
            note=str(note),
        )
        return subprocess.run(
            [sys.executable, "service/worker.py"],
            input=json.dumps(data, default=str),
            text=True,
            stdout=subprocess.PIPE,
            timeout=18 if mode == "submit" else 8,
        )

    child = helper("submit")
    assert (
        child.returncode
        == dict(normal=0, early=0, no_id=71, warming=72, ready=73, stall=74)[case]
    ), child.returncode
    known = note.read_text() if note.exists() else None
    assert (known is None) == (case == "no_id")
    now = c.inspect()
    assert (
        now.request_index_complete
        and now.boot_id
        and now.process_containment_available
        and now.process_cleanup_ready
    )
    for field in (
        "instance_id",
        "version",
        "boot_mode",
        "boot_id",
        "arch",
        "os",
        "process_containment",
    ):
        assert getattr(now, field) == getattr(info, field)
    wrong = helper("lookup", peer.id)
    assert wrong.returncode == 0 and json.loads(wrong.stdout) is None
    result = helper("lookup", known)
    assert result.returncode == 0
    pid = json.loads(result.stdout)
    assert pid and pid != peer.id

    def current():
        p = c.processes.get(pid)
        assert (p.request_id, p.argv, p.cwd, p.timeout_seconds, p.grace_seconds) == (
            req.request_id,
            req.argv,
            req.cwd,
            req.timeout_seconds,
            req.grace_seconds,
        )
        return p

    def finish(process_id, key):
        p = c.processes.wait(process_id, timeout_seconds=8)
        assert p.state == "finished" and p.request_id == key
        if info.os == "linux":

            def confirmed():
                last = c.processes.get(process_id)
                assert (last.request_id, last.exit_code, last.outcome) == (
                    key,
                    p.exit_code,
                    p.outcome,
                )
                return last if last.cleanup == "confirmed" else None

            return wait(confirmed)
        return p

    current()
    live = None
    ack = None
    if case in ("warming", "ready", "no_id", "stall"):
        addr = port(c, str(root), "target")
        try:
            live = query(addr, req.request_id)
        except TimeoutError:
            live = "timeout"

        assert query(other, peer_req.request_id, "check") == "busy"
        assert current().state == "running"
        ack = c.processes.stop(pid)
        assert ack.stop.reason == "client"
    final = finish(pid, req.request_id)
    if ack:
        assert live == {"ready": "ready", "stall": "timeout"}.get(case, "warming")
        if case == "stall":
            assert c.files.stat(str(root / "blocked"))
        assert (
            final.outcome == "stopped"
            and final.stop.reason == "client"
            and not final.stop.forced
            and final.exit_code == 0
        )
    else:
        assert (
            final.outcome == "exited"
            and final.stop is None
            and final.exit_code == (23 if case == "early" else 0)
        )
    rebound = None
    if case != "early":
        rebound = query(other, peer_req.request_id, "check")
        assert rebound == "free"
    assert query(other, peer_req.request_id) == "ready"
    assert c.processes.get(peer.id).stop is None
    c.files.write(str(root / "peer.finish"), b"")
    sibling = finish(peer.id, peer_req.request_id)
    assert sibling.outcome == "exited" and sibling.exit_code == 0 and not sibling.stop
    return dict(
        os=info.os,
        arch=info.arch,
        containment=info.process_containment,
        case=case,
        worker=child.returncode,
        lookup="get" if known else "scan",
        after_loss=live,
        ack=ack.state if ack else None,
        outcome=final.outcome,
        exit=final.exit_code,
        cleanup=final.cleanup,
        rebind=rebound,
        peer=sibling.exit_code,
    )


with ExitStack() as stack:
    d = Path(sys.argv[1]).resolve()
    if len(sys.argv) > 2:
        address, keys, ca, base, python = (
            "127.0.0.1:29487",
            d,
            d / "ca.crt",
            PurePosixPath("/tmp/server251"),
            "/usr/bin/python3",
        )
    else:
        address, keys, ca, base, python = local(stack, d)
    connection = dict(
        origin="https://" + address,
        ca=ca,
        cert=keys / "client.crt",
        key=keys / "client.key",
        connect_timeout=3,
        read_timeout=12,
    )
    with Client(**connection) as c:
        info = c.inspect()
        assert (
            info.process_containment in ("job_object", "cgroup")
            and info.process_containment_available
        )
        with (d / "rows.jsonl").open("x") as out:
            for _ in range(3):
                for case in ("early", "normal", "no_id", "warming", "ready", "stall"):
                    print(
                        json.dumps(trial(c, connection, info, base, python, case)),
                        file=out,
                        flush=True,
                    )
