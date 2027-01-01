"""Measure replacement-only recovery. No submission authority after lost reply."""

import json, subprocess, sys, time, uuid
from contextlib import ExitStack
from pathlib import Path
from remote_agent import AgentError, StartRequest
from triallib import bin_dir, launch, terminate, wait


def record(**row):
    print(row, flush=True)
    with (bin_dir / "rows.jsonl").open("a") as f:
        print(json.dumps(row), file=f)


def find(root, url, case, budget=5):
    log = root / "methods"
    log.write_text("")
    start = time.monotonic()
    with subprocess.Popen(
        [sys.executable, "worker.py", "find", url, root, str(budget)],
        stdout=subprocess.PIPE,
    ) as p:
        try:
            data = p.communicate(timeout=max(0, budget - (time.monotonic() - start)))[0]
            assert p.returncode == 0
        except subprocess.TimeoutExpired:
            terminate(p)
            data = None
    elapsed = time.monotonic() - start
    methods = log.read_text().splitlines()
    assert all(
        m == "GET /v1/agent" or m.startswith("GET /v1/processes?limit=100")
        for m in methods
    ), methods
    if data is None or elapsed > budget:
        record(
            case=case,
            budget=budget,
            seconds=elapsed,
            gets=len(methods),
            result="unresolved cutoff",
        )
        assert budget == 5
        return None
    row = json.loads(data)
    record(case=case, budget=budget, seconds=elapsed, gets=len(methods), **row)
    assert (
        methods[0] == "GET /v1/agent"
        and len(methods) == 1 + row["pages"]
        and row["inspect_bytes"] > 0
    )
    return row


def run(root, n, stack):
    root.mkdir()
    store = root / "state/processes"
    if n:
        subprocess.run([bin_dir / "seed.exe", store], check=True)
    server, c, original, url = launch(root, stack)
    script = """import os,time,pathlib
p=pathlib.Path(str(os.getpid()))
p.touch()
while not pathlib.Path('release').exists():
 if pathlib.Path('challenge').exists(): pathlib.Path(str(p)+'.ack').touch()
 time.sleep(.05)
"""
    args = dict(
        # The Windows venv launcher can run the script under a second PID.
        argv=[sys._base_executable, "-c", script],
        cwd=str(root),
        timeout_seconds=180,
        grace_seconds=1,
        expected_instance_id=original.instance_id,
    )
    sibling = c.processes.start(StartRequest(**args, request_id=str(uuid.uuid4())))
    stack.callback((root / "release").touch)
    peer = wait(lambda: c.processes.get(sibling.id).pid)
    wait((root / str(peer)).exists)
    req = dict(args, request_id=str(uuid.uuid4()))
    (root / "request.json").write_text(json.dumps(req))
    assert (
        subprocess.run(
            [sys.executable, "worker.py", "submit", url, root, "5"], timeout=15
        ).returncode
        == 23
    )
    assert (root / "methods").read_text().splitlines() == ["POST /v1/processes"]
    (target,) = c.processes.list(after=sibling.id).processes
    pid = wait(lambda: c.processes.get(target.id).pid)
    wait((root / str(pid)).exists)
    assert pid != peer and target.request_id == req["request_id"]
    for phase in ("live", "replacement"):
        if phase == "replacement":
            terminate(server)
            server, c, info, url = launch(root, stack)
            assert info.instance_id != original.instance_id
        row = find(root, url, f"{n} {phase}")
        if row is None:
            row = find(root, url, f"{n} {phase} diagnostic", 60)
        assert (
            row["found"] == target.id
            and row["records"] == n + 2
            and row["hits"] == [n // 100 + 1] == [row["pages"]]
        )
    if not n:
        gate = root / "delay"
        gate.touch()
        assert find(root, url, "delayed final page") is None
        assert (root / "blocked").exists()
        gate.unlink()
    # Separate stop authority, after independent identification even on cutoff.
    check = c.processes.get(target.id)
    assert (
        check.state == "running"
        and check.pid == pid
        and check.request_id == req["request_id"]
    )
    c.processes.stop(check.id)
    assert c.processes.wait(check.id).outcome == "stopped"
    (root / "challenge").touch()
    wait((root / f"{peer}.ack").exists)
    assert c.processes.get(sibling.id).stop is None
    (root / "release").touch()
    done = c.processes.wait(sibling.id)
    assert done.outcome == "exited" and done.exit_code == 0 and done.stop is None
    record(case=f"{n} isolated stop", verified=True)
    if n:
        return
    terminate(server)
    path = store / sibling.id / "request.json"
    saved = path.read_bytes()
    duplicate = json.loads((store / target.id / "request.json").read_bytes())
    duplicate["id"] = sibling.id
    path.write_text(json.dumps(duplicate))
    server, c, _, url = launch(root, stack)
    row = find(root, url, "duplicate")
    assert (
        row["complete"] is False
        and row["raw"] == "ambiguous submission"
        and row["hits"] == [1, 1]
        and not row["found"]
    )
    terminate(server)
    path.write_text("{")
    server, c, _, url = launch(root, stack)
    row = find(root, url, "hidden")
    assert row["complete"] is False and row["raw"] == target.id and not row["found"]
    terminate(server)
    path.write_bytes(saved)
    server, c, _, url = launch(root, stack, age=1)

    def expired():
        try:
            c.processes.get(target.id)
        except AgentError as e:
            assert e.code == "process_not_found"
            return True

    wait(expired)
    row = find(root, url, "expired")
    assert (
        row["complete"] is True
        and not row["found"]
        and row["hits"] == []
        and row["raw"] == "submission not confirmed"
    )


for n in (0, 5000):
    with ExitStack() as stack:
        run(bin_dir / str(uuid.uuid4()), n, stack)
