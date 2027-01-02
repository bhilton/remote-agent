"""Drive the unmodified agent with a separate framework coordinator."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from dataclasses import replace
import json
from pathlib import Path
import subprocess
import sys
from threading import Event
from time import monotonic, sleep

from remote_agent import (
    AgentError,
    AgentTimeoutError,
    Client,
    StartRequest,
    new_request_id,
)

sys.path.insert(0, str(Path("examples/workload").resolve()))
from callbacks import Delivery
from coordinator import Parent
from disconnect import Transition
from framework import Progress, WorkloadEvent
from remote import ready_instance

keys = Path(sys.argv[1])


def guest(cmd):
    """Use the independent VM management channel."""
    return subprocess.check_output(["ssh", "-T", *sys.argv[2:], cmd], timeout=5)


@contextmanager
def unavailable():
    """Pause only the agent main process in the disposable guest."""
    try:
        guest("sudo systemctl kill --kill-whom=main --signal=STOP grants")
        yield
    finally:
        guest("sudo systemctl kill --kill-whom=main --signal=CONT grants")


def client(seconds):
    """Create an independent mTLS connection pool."""
    return Client(
        "https://127.0.0.1:29485",
        ca=keys / "ca.crt",
        cert=keys / "client.crt",
        key=keys / "client.key",
        read_timeout=seconds,
        connect_timeout=seconds,
    )


def read(c, path, lines=1):
    """Wait for a complete fixture record."""
    end = monotonic() + 3
    while monotonic() < end:
        try:
            with c.files.read(path) as src:
                data = b"".join(src).decode().splitlines()
            if len(data) == lines:
                return [json.loads(line) for line in data]
        except AgentError as exc:
            if exc.code != "file_not_found":
                raise
        sleep(0.01)
    raise TimeoutError(path)


def miss(short):
    """Require an actual failed health inspection."""
    try:
        short.inspect()
    except AgentTimeoutError:
        return
    raise AssertionError("expected health timeout")


def checks():
    """Exercise denial retention and the absolute budget independently."""
    p = Parent("owner", monotonic() + 3)
    r = Transition("owner", "a", "sleep", 1)
    assert p.admit() and not p.grant(r)
    p.sibling = False
    assert not p.grant(r) and not p.grant(replace(r, transition_id="A"))
    assert not p.grant(Transition("owner", "b", "sleep", 4))
    assert not p.grant(Transition("owner", "reboot", "reboot", 1))
    assert p.grant(replace(r, transition_id="c"))
    assert not p.admit() and not p.grant(replace(r, transition_id="d"))


def run(c, short, pool, late, unrelated):
    """Hold callback delivery through both transitions and all health decisions."""
    before = c.inspect()
    assert ready_instance(before, "normal", "cgroup")
    attempt = new_request_id()
    root = "/tmp/grants/" + attempt
    c.files.mkdir(root, exclusive=True)
    c.files.write(
        root + "/workload.py", Path("repeated-disconnect/workload.py").read_bytes()
    )
    req = StartRequest(
        request_id=attempt,
        expected_instance_id=before.instance_id,
        argv=("/usr/bin/python3", root + "/workload.py", root),
        timeout_seconds=30,
    )
    start = monotonic()
    parent = Parent(attempt, start + 30)
    pid = c.processes.start(req).id
    entered, release, done = Event(), Event(), Event()

    def stall(event):
        entered.set()
        release.wait(25)
        done.set()

    delivery = Delivery(stall)
    delivery.offer(WorkloadEvent(attempt, 1, Progress(1, 2), "live"))
    transitions = []
    trace = []
    markers = []

    def record(event, **fields):
        assert entered.is_set() and not done.is_set()
        trace.append(dict(event=event, t=round(monotonic() - start, 4), **fields))

    def publish(marker):
        assert parent.allowed() and not parent.admit()
        c.files.write(root + "/control/" + marker, b"")
        markers.append(marker)
        if marker == "first.ack":
            raise ConnectionError("discard successful upload reply")

    try:
        assert entered.wait(2)
        for i, name in enumerate(("first", "second")):
            data = read(c, root + "/" + name + ".request")[0]
            tr = Transition(*data)
            assert tr.transition_id == name
            transitions.append(tr)
            marker = parent.grant(tr)
            assert marker == name + ".ack"
            end = parent.decisions[name]
            record(name, expiry=round(end - start, 4))
            try:
                publish(marker)
            except ConnectionError:
                assert i == 0 and parent.pending == tr
                record("reply_discarded")
            assert read(c, root + "/actions", i + 1)[-1] == data
            assert not parent.grant(tr)
            if i:
                assert not parent.grant(transitions[0])
                assert not parent.recover(
                    transitions[0],
                    before,
                    before,
                    assigned=True,
                    evidence=True,
                    process=True,
                )
                assert parent.pending == tr and end == parent.decisions[name]
                record("stale_rejected")
            with unavailable():
                miss(short)
                assert parent.missed(name)
                record("miss_excused")
                if i and late:
                    delayed = pool.submit(c.inspect)
                    sleep(max(0, end - monotonic()))
                    assert (
                        delayed.running()
                        and not parent.allowed()
                        and not parent.admit()
                    )
                    record("expired", blocked=True, reserved=True)
                    miss(short)
                    assert delayed.running() and not parent.missed("expired")
                    record("post_expiry_failed")
                    assert not parent.grant(tr)
            if i and late:
                assert delayed.result(timeout=4).boot_id == before.boot_id
            else:
                assert parent.allowed()
            assigned = guest("cat /tmp/grants/ca.crt") == (keys / "ca.crt").read_bytes()
            now = c.inspect()
            snap = c.processes.get(pid)
            live = (
                snap.request_id == attempt
                and snap.argv == req.argv
                and snap.state == "running"
            )
            action = read(c, root + "/actions", i + 1)[-1] == data
            proof = dict(assigned=assigned, evidence=action, process=live)
            for key in proof:
                assert not parent.recover(tr, before, now, **(proof | {key: False}))
            assert not parent.recover(
                tr, before, replace(now, boot_id="different"), **proof
            )
            assert not parent.recover(
                tr, before, replace(now, process_cleanup_ready=False), **proof
            )
            assert not parent.recover(
                tr, before, replace(now, version="different"), **proof
            )
            assert not parent.admit()
            assert parent.recover(tr, before, now, **proof)
            assert not parent.allowed() and not parent.grant(tr)
            record("verified", early=monotonic() < end)
            assert trace[-1]["early"] == (not (i and late))
            if i == 0:
                c.files.write(root + "/first.resume", b"")
        assert all(not parent.grant(tr) for tr in transitions)
        assert len(parent.decisions) == 2 and markers == ["first.ack", "second.ack"]
        if unrelated:
            with unavailable():
                miss(short)
                assert not parent.missed("unrelated")
                record("unrelated_failed", inside_original=monotonic() < end)
                assert trace[-1]["inside_original"] == (not late)
        c.files.write(root + "/second.resume", b"")
        final = c.processes.wait(pid, timeout_seconds=3)
        assert final.outcome == "exited" and final.exit_code == 0
        assert c.processes.get(pid).cleanup == "confirmed"
        assert monotonic() < parent.deadline
        assert parent.failures == (["expired"] if late else []) + (
            ["unrelated"] if unrelated else []
        )
        assert parent.admit() == (not unrelated)
        record("finished", cleanup="confirmed", withdrawn=parent.withdrawn)
    finally:
        release.set()
        assert delivery.finish().complete
    print(
        json.dumps(
            dict(
                late=late,
                unrelated=unrelated,
                markers=markers,
                trace=trace,
                failures=parent.failures,
                exit=final.exit_code,
            )
        ),
        flush=True,
    )


checks()
with client(6) as c, client(0.2) as short, ThreadPoolExecutor(1) as pool:
    for _ in range(3):
        for late in (False, True):
            for unrelated in (False, True):
                run(c, short, pool, late, unrelated)
