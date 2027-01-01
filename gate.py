"""Observe runner loss before job assignment, separate from the shipped trials."""

import json
import subprocess
import time
import uuid
from contextlib import ExitStack
from pathlib import Path

from probe_handles import Process, parents, wait

from remote_agent import Client, StartRequest


def _read(path):
    try:
        return path.read_text().strip()
    except FileNotFoundError, PermissionError:
        return ""


def _challenge(root):
    token = uuid.uuid4().hex
    marker = root / "next"
    marker.write_text(token)

    def publish():
        try:
            return marker.replace(root / "sibling.ask")
        except PermissionError:
            # The sibling can still have the previous challenge open on Windows.
            return None

    wait(publish, "sibling challenge publication", 5)
    wait(lambda: _read(root / "sibling.reply") == token, "sibling challenge", 5)


def _observe(client, request, accepted):
    p = client.processes.get(accepted.id)
    assert p.id == accepted.id and p.request_id == request.request_id
    return dict(
        state=p.state,
        pid=p.pid,
        outcome=p.outcome,
        interrupt_reason=p.interrupt_reason,
        exit_code=p.exit_code,
        cleanup=p.cleanup,
        started_at=p.started_at,
        finished_at=p.finished_at,
    )


def _trial(exe, creds, root, form, fault):
    root.mkdir()
    work = root / "phase"
    work.mkdir()
    (work / "instrument").touch()
    server = creds / "agent"
    auth = creds / "controller"
    config = root / "agent.json"
    config.write_text(
        json.dumps(
            {
                "listen": "127.0.0.1:0",
                "state_dir": "state",
                "tls": {
                    "certificate": str(server / "agent.crt"),
                    "private_key": str(server / "agent.key"),
                    "client_ca": str(server / "client-ca.crt"),
                },
            }
        )
    )
    binary = str(exe.parent / "phase.exe")
    with ExitStack() as stack:
        service = subprocess.Popen([exe, "serve", "--config", config])
        stack.callback(service.wait, timeout=10)
        stack.callback(service.kill)
        listen = root / "state" / "agent" / "listen.json"
        addr = json.loads(wait(lambda: _read(listen), "gate agent"))["address"]
        c = stack.enter_context(
            Client(
                "https://" + addr,
                ca=auth / "agent-ca.crt",
                cert=auth / "client.crt",
                key=auth / "client.key",
                connect_timeout=5,
                read_timeout=5,
            )
        )
        info = c.inspect()
        assert info.process_containment == "job_object"
        options = dict(
            expected_instance_id=info.instance_id, grace_seconds=0, timeout_seconds=45
        )
        sibling = c.processes.start(
            StartRequest(
                **options,
                request_id=str(uuid.uuid4()),
                cwd=str(root),
                argv=[binary, "sibling"],
            )
        )
        _challenge(root)
        # A very fast sibling may answer before the start journal is durable.
        wait(lambda: c.processes.get(sibling.id).pid, "sibling started", 5)
        peer = c.processes.get(sibling.id)
        assert peer.state == "running" and peer.pid == int(_read(root / "sibling.pid"))
        peer_handle = Process(peer.pid, stack)
        peer_runner = Process(parents()(peer.pid), stack)

        command = (
            dict(argv=[binary, "executor"])
            if form == "executor"
            else dict(
                script=f'@"{binary}" tool && "{binary}" hold && echo ok>final\r\n'
            )
        )
        request = StartRequest(
            **options, request_id=str(uuid.uuid4()), cwd=str(work), **command
        )
        accepted = c.processes.start(request)
        runner_pid, child_pid = map(
            int, wait(lambda: _read(work / "suspended"), "gate").split()
        )
        runner = Process(runner_pid, stack)
        child = Process(child_pid, stack)
        assert parents()(child_pid) == runner_pid
        before = _observe(c, request, accepted)
        assert before["state"] == "accepted" and before["pid"] is None
        assert not runner.gone() and not child.gone()
        if fault == "runner_loss":
            runner.kill()
        else:
            (work / "reject").touch()

        first = _observe(c, request, accepted)

        def completed():
            snapshot = _observe(c, request, accepted)
            return snapshot if snapshot["state"] == "finished" else None

        wait(completed, "gate settlement", 8)
        wait(runner.gone, "runner exit", 5)
        time.sleep(1)
        last = completed()
        assert last and last["started_at"] is None and last["pid"] is None
        _challenge(root)
        assert c.processes.get(sibling.id).state == "running"
        assert not peer_handle.gone() and not peer_runner.gone()
        result = dict(
            form=form,
            fault=fault,
            stage="pre_assignment",
            id=accepted.id,
            request_id=request.request_id,
            before=before,
            first=first,
            last=last,
            cleanup_ready=c.inspect().process_cleanup_ready,
            sibling_challenge=True,
            runner_gone=runner.gone(),
            child_alive=not child.gone(),
            tool_marker=(work / "tool.pid").exists(),
            final_marker=(work / "final").exists(),
        )
        print("PRE-TEARDOWN", json.dumps(result), flush=True)
        if result["child_alive"]:
            child.kill()
        wait(child.gone, "suspended child teardown", 5)
        c.processes.stop(sibling.id)
        wait(peer_handle.gone, "sibling teardown", 5)
        wait(peer_runner.gone, "sibling runner teardown", 5)
        result.update(
            observer_killed_child=result["child_alive"], teardown_verified=True
        )
        assert not result["tool_marker"] and not result["final_marker"]
        if fault == "runner_loss":
            assert (
                last["outcome"] == "interrupted"
                and last["interrupt_reason"] == "runner_lost"
            )
        else:
            assert last["outcome"] == "start_failed" and not result["child_alive"]
            assert (
                "putting the command into its job object"
                in c.processes.get(accepted.id).detail
            )
        return result


def run(agent_exe: Path, creds: Path, parent: Path):
    """Return four pre-assignment observations under a disposable watchdog job."""
    return [
        _trial(
            agent_exe.resolve(),
            creds.resolve(),
            parent.resolve() / f"gate-{form}-{fault}",
            form,
            fault,
        )
        for form in ("script", "executor")
        for fault in ("assignment_error", "runner_loss")
    ]
