"""Run stock stop races and controlled publication orderings over mTLS."""

import faulthandler
import json
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from time import monotonic, sleep
from unittest.mock import patch

from remote_agent import AgentError, Client, StartRequest, new_request_id

sample = Path(sys.argv[1]).resolve() / "examples/workload"
sys.path.insert(0, str(sample))
import prepared
import remote
import supervision
from framework import Workload

root = Path("/tmp/phase")
prog = str(root / "testprog")


def connect(port):
    p = Path("creds/controller")
    return Client(
        f"https://127.0.0.1:{port}",
        ca=p / "agent-ca.crt",
        cert=p / "client.crt",
        key=p / "client.key",
        connect_timeout=3,
        read_timeout=10,
    )


def wait(check, interval=0.02):
    until = monotonic() + 8
    while monotonic() < until:
        try:
            if value := check():
                return value
        except AgentError as exc:
            if exc.code != "file_not_found":
                raise
        sleep(interval)
    raise TimeoutError(check)


def row(**kwargs):
    print(json.dumps(kwargs), flush=True)


def confirmed(get, pid):
    def fresh():
        p = get(pid)
        return p if p.cleanup == "confirmed" else None

    return wait(fresh)


def stock(c, mode):
    base = root / new_request_id()
    c.files.mkdir(str(base))
    asked, addr, release, done = [
        base / k for k in ("asked", "addr", "release", "done")
    ]
    if mode == "active":
        steps = (f"ignore:{asked}", f"mark:{addr}", f"await:{asked}", "exit:0")
    else:
        steps = (
            f"spawn:ignore:{asked}|listen:{addr}|await:{release}|mark:{done}",
            f"await:{addr}",
            "exit:0",
        )
    timeout = 2 if mode == "expired" else 15
    req = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=c.inspect().instance_id,
        argv=(prog, "steps", *steps),
        timeout_seconds=timeout,
        grace_seconds=12,
    )
    start = c.processes.start
    seen = []

    def store(request):
        p = start(request)
        seen.append(p.id)
        return p

    with patch.object(c.processes, "start", store), ThreadPoolExecutor(1) as pool:
        t = monotonic()
        f = pool.submit(supervision.supervise, c, req, reconciliation_seconds=6)
        try:
            pid = wait(lambda: seen and seen[0])
            wait(lambda: c.files.stat(str(addr if mode == "active" else asked)))
            assert monotonic() - t < timeout
            if mode in ("active", "late"):
                recorded = c.processes.stop(pid)
            elif mode == "expired":

                def stopped():
                    p = c.processes.get(pid)
                    return p if p.stop else None

                recorded = wait(stopped, 0.1)
            else:
                recorded = None
            if recorded:
                assert recorded.stop.reason == "client" and not recorded.stop.forced
                if mode != "active":
                    assert recorded.state == "running"
        finally:
            c.files.write(str(release), b"")
        obs = f.result(10)
        elapsed = monotonic() - t
    assert obs.error is None and obs.deadline_expired == (mode == "expired")
    assert (elapsed >= timeout) == obs.deadline_expired

    final = confirmed(c.processes.get, pid)
    for p in (obs.process, final, c.processes.stop(pid)):
        assert supervision.matches(req, p) and p.id == pid and p.state == "finished"
        assert p.exit_code == 0 and p.outcome == (
            "stopped" if mode == "active" else "exited"
        )
        assert p.stop == (recorded.stop if recorded else None)
        assert p.leftover_children_stopped == int(mode != "active")
    if mode != "active":
        c.files.stat(str(done))
    row(
        mode=mode,
        seconds=elapsed,
        deadline=obs.deadline_expired,
        stop=bool(final.stop),
        outcome=final.outcome,
        code=final.exit_code,
        leftovers=final.leftover_children_stopped,
        cleanup=final.cleanup,
    )


def gated(c, kind, mode):
    admit = mode in ("clean", "past")
    info = c.inspect()
    target = root / new_request_id()
    c.files.mkdir(str(target))
    evidence = sample / "testdata/success.jsonl"
    start = c.processes.start
    get = c.processes.get
    check = supervision.recheck_cleanup
    ids = []
    delayed = []
    rechecks = []

    def gate(pid, name):
        return str(root / f"{pid}.{name}")

    def open_gate(pid, name):
        c.files.write(gate(pid, name + ".go"), b"")

    def begin(request):
        p = start(request)
        ids.append(p.id)
        if len(ids) > 1:
            open_gate(p.id, "runner")
            return p
        if mode != "clean":
            delayed.append(pool.submit(c.processes.stop, p.id))
            wait(lambda: c.files.stat(gate(p.id, "stop.ready")))
        path = (
            Path(request.argv[request.argv.index("--workspace") + 1])
            if kind == "prepared"
            else target
        )
        if kind == "prepared":
            wait(lambda: c.files.stat(str(path / "ready.json")))
        c.files.write(str(path / "exit"), b"")
        # An already parked wait wakes on runner exit. Order its first read after append.
        wait(lambda: c.files.stat(gate(p.id, "runner.ready")))
        return p

    def reread(pid):
        p = get(pid)
        rechecks.append(p)
        if mode != "timeout" and p.cleanup == "unconfirmed":
            open_gate(pid, "runner")
        return p

    def reconcile(client, request, first, until):
        pid = first.id
        if pid != ids[0]:
            return check(client, request, first, until)
        assert first.cleanup == "unconfirmed" and first.stop is None
        assert (
            first.outcome == "exited"
            and first.exit_code == 0
            and first.leftover_children_stopped == 0
        )
        if delayed and mode != "past":
            open_gate(pid, "stop")
            ack = delayed[0].result(4)
            assert (
                ack.state == "finished"
                and ack.cleanup == "unconfirmed"
                and ack.stop.reason == "client"
            )
        with patch.object(c.processes, "get", reread):
            current = check(client, request, first, until)
        if mode == "past":
            # The stop was pending at exit but publishes after the last GET.
            assert current.status == "confirmed" and current.observed_stop is None
            open_gate(pid, "stop")
            ack = delayed[0].result(4)
            assert (
                ack.state == "finished"
                and ack.stop.reason == "client"
                and ack.cleanup == "confirmed"
            )
        return current

    seconds = 1 if mode == "timeout" else 5
    with (
        ThreadPoolExecutor(1) as pool,
        patch.object(c.processes, "start", begin),
        patch.object(supervision, "recheck_cleanup", reconcile),
    ):
        try:
            if kind == "prepared":
                result = prepared.run_prepared(
                    client=c,
                    executor=Path("prepare"),
                    remote_root=str(target),
                    target=("linux", "arm64"),
                    expected_version=info.version,
                    expected_boot_mode="normal",
                    manifest_url="https://example.invalid/manifest",
                    digest="a" * 64,
                    reconciliation_seconds=seconds,
                )
                phase = result.prepare
                assert phase.evidence.complete and phase.evidence.verdict == "passed", (
                    phase
                )
                assert (result.run is not None) == admit == phase.success
                if admit:
                    c.files.stat(str(result.workspace / "admitted"))
                assert phase.error == (
                    "stop recorded during cleanup" if mode in ("late", "timeout") else None
                ), phase
            else:
                c.files.write(str(target / "events.jsonl"), evidence.read_bytes())
                c.files.write(
                    str(target / "artifacts/data.bin"),
                    bytes(range(3)),
                    create_parents=True,
                )
                local = Path(target.name)
                local.mkdir()
                req = StartRequest(
                    request_id=new_request_id(),
                    expected_instance_id=info.instance_id,
                    argv=(prog, "steps", f"await:{target}/exit", "exit:0"),
                    timeout_seconds=15,
                )
                phase = remote._run_prepared(
                    c,
                    Workload("fixture", 3, 10),
                    req,
                    target,
                    local,
                    expected_containment="cgroup",
                    reconciliation_seconds=seconds,
                    evidence_seconds=5,
                    on_event=None,
                )
                assert phase.evidence_complete and phase.workload_verdict == "passed"
                assert phase.success == (mode != "timeout"), phase
        finally:
            for pid in ids:
                open_gate(pid, "stop")
                open_gate(pid, "runner")
    assert len(ids) == 1 + int(kind == "prepared" and admit)
    first = phase.process
    assert (
        not first.stop and first.cleanup == "unconfirmed" and not phase.deadline_expired
    )
    assert rechecks and rechecks[0].cleanup == "unconfirmed"
    assert (
        phase.cleanup
        == rechecks[-1].cleanup
        == ("unconfirmed" if mode == "timeout" else "confirmed")
    )

    final = confirmed(get, first.id)
    stop = delayed[0].result().stop if delayed else None
    assert final.stop == stop
    assert phase.observed_stop == (None if mode == "past" else stop)
    for p in [*rechecks, final]:
        assert (
            p.id == first.id
            and p.request_id == first.request_id
            and p.argv == first.argv
            and p.timeout_seconds == first.timeout_seconds
        )
        assert p.state == "finished" and p.outcome == "exited" and p.exit_code == 0
        if p is not final:
            assert p.stop == (None if mode == "past" else stop)
    row(
        kind=kind,
        mode=mode,
        first=[first.outcome, first.exit_code, first.cleanup, bool(first.stop)],
        observed_stop=bool(phase.observed_stop),
        recheck_stop=bool(rechecks[0].stop),
        reads=len(rechecks),
        deadline=phase.deadline_expired,
        effective=phase.cleanup,
        error=phase.error,
        success=phase.success,
        commands=len(ids),
        final=final.cleanup,
        final_stop=bool(final.stop),
    )


if __name__ == "__main__":
    faulthandler.dump_traceback_later(100, exit=True)
    with connect(47326) as c, connect(47327) as other:
        for i in range(int(sys.argv[2])):
            for m in ("after", "active", "late", "expired"):
                stock(c, m)
            for kind in ("prepared", "events"):
                for m in ("clean", "late", "timeout", "past"):
                    gated(other, kind, m)
