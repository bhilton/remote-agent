"""Observe a phase and its sibling before independent teardown."""

import json
import os
import subprocess
import sys
import tempfile
import time
import uuid
from contextlib import ExitStack
from importlib.metadata import version
from pathlib import Path

from probe_handles import Process, challenge, parents, text, wait, win

import remote_agent
from remote_agent import AgentError, Client, StartRequest

bin_dir = Path(sys.argv[1]).resolve()
phase = bin_dir / "phase.exe"
creds = bin_dir / "credentials"
faults = ["finish", "stop", "root", "replace", "runner", "timed", "untimed", "keep"]
timer = 6


def connect(url):
    p = creds / "controller"
    return Client(
        url,
        ca=p / "agent-ca.crt",
        cert=p / "client.crt",
        key=p / "client.key",
        connect_timeout=3,
        read_timeout=6,
    )


def terminate(proc):
    if proc.poll() is None:
        proc.kill()
    proc.wait(5)


def launch(root, stack, mode, binary="agent.exe"):
    cfg = root / "config.json"
    p = creds / "agent"
    cfg.write_text(
        json.dumps(
            {
                "listen": "127.0.0.1:0",
                "state_dir": "state",
                "tls": {
                    "certificate": str(p / "agent.crt"),
                    "private_key": str(p / "agent.key"),
                    "client_ca": str(p / "client-ca.crt"),
                },
                "processes": {} if win else {"containment": mode},
            }
        )
    )
    server = subprocess.Popen([bin_dir / binary, "serve", "--config", cfg], cwd=root)
    stack.callback(terminate, server)

    def address():
        assert server.poll() is None
        try:
            info = json.loads((root / "state/agent/listen.json").read_bytes())
        except FileNotFoundError, PermissionError:
            return
        if info["pid"] == server.pid:
            return "https://" + info["address"]

    url = wait(address, "startup")
    client = stack.enter_context(connect(url))
    info = client.inspect()

    assert info.process_containment == mode and info.process_containment_available
    return server, client, info, url


def command(kind):
    if kind == "executor":
        return {"argv": [str(phase), "executor"]}
    if win:
        return {
            "script": f'@echo off\r\n"{phase}" tool || exit /b 2\r\n'
            f'"{phase}" hold || exit /b 3\r\necho ok>final\r\n'
        }
    return {"script": f'set -eu\n"{phase}" tool\n"{phase}" hold\necho ok >final\n'}


def controller(url, root):
    with connect(url) as client:
        req = StartRequest(**json.loads((root / "request").read_bytes()))
        p = client.processes.start(req)
        (root / "submitted.tmp").write_text(p.id)
        (root / "submitted.tmp").rename(root / "submitted")
        wait(lambda: (root / "die").exists(), "controller injection")
        os._exit(23)


def summary(p):
    return dict(
        state=p.state,
        outcome=p.outcome,
        exit=p.exit_code,
        cleanup=p.cleanup,
        stop=p.stop.reason if p.stop else None,
        reason=p.interrupt_reason,
        leftovers=p.leftover_children_stopped,
    )


def trial(root, mode, kind, fault, stack):
    server, c, info, url = launch(root, stack, mode)
    base = dict(expected_instance_id=info.instance_id, cwd=str(root), grace_seconds=0)
    other = c.processes.start(
        StartRequest(
            **base,
            request_id=uuid.uuid4().hex,
            argv=[str(phase), "sibling"],
            timeout_seconds=50,
        )
    )

    def pin(name):
        return Process(int(wait(lambda: text(root / (name + ".pid")), name)), stack)

    sibling = pin("sibling")
    wait(lambda: c.processes.get(other.id).pid == sibling.pid, "sibling started")
    peer_runner = Process(parents()(sibling.pid), stack)
    challenge(root, "sibling")
    loss = fault in ("timed", "untimed")
    limit = {"timed": timer, "untimed": None}.get(fault, 45)
    request = dict(
        **base, request_id=uuid.uuid4().hex, timeout_seconds=limit, **command(kind)
    )
    if fault == "keep":
        request["leftover_children"] = "keep"
    if fault == "blocked":
        request["grace_seconds"] = 3
        (root / "delay").touch()
    posted = time.monotonic()
    if loss:
        (root / "request").write_text(json.dumps(request))
        owner = subprocess.Popen([sys.executable, __file__, bin_dir, url, root])
        stack.callback(terminate, owner)
        pid = wait(lambda: text(root / "submitted"), "submission")
    else:
        pid = c.processes.start(StartRequest(**request)).id
    tool = pin("tool")
    helper = pin("helper")
    first = wait(
        lambda: p if (p := c.processes.get(pid)).state == "running" else None, "running"
    )
    assert first.request_id == request["request_id"] and first.timeout_seconds == limit
    leader = Process(first.pid, stack)
    parent = parents()
    assert parent(tool.pid) == leader.pid and parent(helper.pid) == tool.pid
    runner = Process(parent(leader.pid), stack)
    assert parent(runner.pid) == server.pid
    if win:
        wait(lambda: (root / "nested").exists(), "nested membership")
    else:
        assert os.getsid(helper.pid) == helper.pid
        if mode == "cgroup":
            assert leader.group == tool.group == helper.group != sibling.group
        else:
            assert os.getpgid(leader.pid) != os.getpgid(helper.pid)
    (root / "tool.exit").touch()
    wait(tool.gone, "tool exit")
    hold = pin("hold")
    assert parents()(hold.pid) == leader.pid
    pins = {"runner": runner, "phase": leader, "hold": hold, "helper": helper}

    def alive():
        return [name for name, h in pins.items() if not h.gone()]

    def read():
        current = c.processes.get(pid)
        assert (current.request_id, current.pid, current.started_at) == (
            first.request_id,
            first.pid,
            first.started_at,
        )
        return current

    def continuity():
        assert read().state == "running" and len(alive()) == 4
        challenge(root, "helper")

    def independent():
        assert not sibling.gone() and c.processes.get(other.id).state == "running"
        challenge(root, "sibling")

    continuity()
    row = dict(mode=mode, kind=kind, fault=fault, timeout=limit, tool_exited=True)
    print("inject", mode, kind, fault, flush=True)
    if fault == "replace":
        terminate(server)
        challenge(root, "helper")
        challenge(root, "sibling")
        server, c, new, url = launch(root, stack, mode)
        assert new.boot_id == info.boot_id and new.instance_id != info.instance_id
        row["adopted"] = summary(read())
        continuity()
        independent()
    if fault in ("finish", "replace", "keep"):
        (root / "finish").touch()
    elif fault == "stop":
        ack = c.processes.stop(pid)
        assert ack.stop and ack.stop.reason == "client"
        row["ack"] = summary(ack)
    elif fault in ("root", "runner", "blocked"):
        pins["phase" if fault == "root" else "runner"].kill()
    elif loss:
        assert owner.poll() is None
        (root / "die").touch()
        assert owner.wait(4) == 23
        row["death_after_submit"] = time.monotonic() - posted
        assert row["death_after_submit"] < timer - 1
        continuity()
        independent()

    def marker(tag):
        wd = root / tag
        wd.mkdir()
        try:
            extra = c.processes.start(
                StartRequest(
                    expected_instance_id=c.inspect().instance_id,
                    request_id=uuid.uuid4().hex,
                    argv=[str(phase), "probe"],
                    cwd=str(wd),
                    timeout_seconds=3,
                )
            )
        except AgentError as err:
            assert not (wd / "ran").exists()
            return [err.status, err.code]
        done = c.processes.wait(extra.id, timeout_seconds=4)
        assert done.exit_code == 0 and (wd / "ran").exists()
        return "ran"

    t = time.monotonic()
    p = read()
    row["immediate"] = summary(p)
    observed_first = time.monotonic()
    row["live_first"] = alive()
    row["agent_pid"] = server.pid
    row["pids"] = {name: pin.pid for name, pin in pins.items()}
    row["process_id"] = pid
    row["request_id"] = first.request_id
    row["sibling_pid"] = sibling.pid
    row["tool_pid"] = tool.pid
    row["ready_first"] = c.inspect().process_cleanup_ready
    if fault == "blocked":
        wait(lambda: not c.inspect().process_cleanup_ready, "admission closed", 2)
    if row["ready_first"] is False or fault == "blocked":
        row["admission"] = marker("before")
        row["diagnostic"] = summary(read())
        with c.processes.stdout(pid) as output:
            row["bytes_read"] = len(b"".join(output))
        independent()
        row["ready_diagnostics"] = c.inspect().process_cleanup_ready
    if fault == "untimed":
        time.sleep(timer + 1)
        continuity()
        p = read()
    else:
        while p.state != "finished" and time.monotonic() - t < 12:
            time.sleep(0.02)
            p = read()
        if p.state == "finished":
            row["finished"] = summary(p)
            if row["immediate"]["state"] == "finished":
                row["live_finished"] = row["live_first"]
                row["seen_s"] = observed_first - t
            else:
                row["live_finished"] = alive()
                row["seen_s"] = time.monotonic() - t
            until = time.monotonic() + 5
            while p.cleanup == "unconfirmed" and time.monotonic() < until:
                time.sleep(0.05)
                p = read()
                assert p.state == "finished"
    row["latest"] = summary(p)
    row["at_snapshot"] = alive()
    row["window_s"] = time.monotonic() - t

    row["ready"] = c.inspect().process_cleanup_ready
    if fault == "blocked":
        assert row["ready"] and row["admission"] == [503, "cleanup_unconfirmed"]
        row["after"] = marker("after")
        assert row["after"] == "ran"
    independent()
    row["sibling"] = True
    time.sleep(0.6)
    row["survivors"] = alive()
    if "helper" in row["survivors"]:
        challenge(root, "helper")
        row["helper_answered"] = True
    try:
        with c.files.read(str(root / "final")) as result:
            row["final"] = b"".join(result).decode().strip()
    except AgentError as err:
        assert err.code == "file_not_found"
        row["final"] = None
    try:
        local = (root / "final").read_text().strip()
    except FileNotFoundError:
        local = None
    assert local == row["final"]
    assert time.monotonic() - posted < 40
    print("BEFORE TEARDOWN", json.dumps(row), flush=True)
    # Never count fixture cleanup as evidence of autonomous recovery.
    if fault == "untimed":
        c.processes.stop(pid)
        wait(lambda: read().state == "finished", "cleanup stop")
    c.processes.stop(other.id)
    wait(sibling.gone, "sibling teardown")
    wait(peer_runner.gone, "sibling runner teardown")
    for name in ["helper", "hold", "phase", "runner"]:
        if not pins[name].gone():
            pins[name].kill()
    wait(lambda: not alive(), "fixture teardown")
    row["teardown"] = True
    return row


def paths(dest):
    import shutil

    rows = []
    for binary in ["baseline.exe", "raw.exe", "agent.exe"]:
        root = dest / binary
        root.mkdir()
        decoy = root / "phase.exe"
        shutil.copyfile(phase, decoy)
        with ExitStack() as stack:
            _, c, info, _ = launch(root, stack, "job_object", binary)
            for case in ["absolute", "relative", "extensionless", "missing"]:
                wd = root / ("probe space " + case)
                wd.mkdir()
                local = wd / "phase.exe"
                double = wd / "phase.exe.exe"
                shutil.copyfile(phase, double if case == "missing" else local)
                app = {"absolute": str(local), "extensionless": r".\phase"}.get(
                    case, r".\phase.exe"
                )
                accepted = c.processes.start(
                    StartRequest(
                        request_id=uuid.uuid4().hex,
                        expected_instance_id=info.instance_id,
                        argv=[app, "identify"],
                        cwd=str(wd),
                        timeout_seconds=5,
                    )
                )
                done = c.processes.wait(accepted.id, timeout_seconds=10)
                assert done.state == "finished"
                identity = wd / "identity"
                image = None
                if identity.exists():
                    actual, argv0 = identity.read_text().splitlines()
                    assert argv0 == app and done.exit_code == 0
                    image = next(
                        label
                        for label, file in [
                            ("requested", local),
                            ("runner", decoy),
                            ("double", double),
                        ]
                        if file.exists() and file.samefile(actual)
                    )
                else:
                    assert done.outcome == "start_failed"
                row = dict(
                    binary=binary,
                    case=case,
                    outcome=done.outcome,
                    exit=done.exit_code,
                    image=image,
                )
                print("IDENTITY", row, flush=True)
                rows.append(row)
                if binary != "raw.exe" or case == "absolute":
                    assert image == (None if case == "missing" else "requested")
    return rows


def main():
    assert version("remote-agent-client") == "0.1.61"
    assert Path(remote_agent.__file__).is_relative_to(sys.prefix)
    with tempfile.TemporaryDirectory() as scratch:
        dest = Path(scratch)
        (bin_dir / "paths.json").write_text(json.dumps(paths(dest), indent=2))
        with (bin_dir / "rows.jsonl").open("x") as output:
            for mode in ["job_object"] if win else ["cgroup", "process_group"]:
                for idx, fault in enumerate(
                    faults + (["blocked"] if mode == "cgroup" else [])
                ):
                    for kind in (
                        ["executor", "script"] if idx % 2 else ["script", "executor"]
                    ):
                        root = dest / (mode + kind + fault)
                        root.mkdir()
                        with ExitStack() as stack:
                            row = trial(root, mode, kind, fault, stack)
                            print(json.dumps(row), file=output, flush=True)
        if win:
            import gate

            data = gate.run(bin_dir / "agent.exe", creds, dest)
            (bin_dir / "gate.json").write_text(json.dumps(data, indent=2))


if __name__ == "__main__":
    if len(sys.argv) > 2:
        controller(sys.argv[2], Path(sys.argv[3]))
    else:
        main()
