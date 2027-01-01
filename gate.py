"""Observe runner loss at the first suspended gate after atomic assignment."""

import json
import subprocess
import time
import uuid
from contextlib import ExitStack
from pathlib import Path

from probe_handles import Process, challenge, parents, text, wait

from remote_agent import Client, StartRequest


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
    invalid = fault == "invalid"
    (work / ("atomic-invalid-235" if invalid else "atomic-hold-235")).touch()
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
        addr = json.loads(wait(lambda: text(listen), "gate agent"))["address"]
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
        challenge(root, "sibling")
        # A very fast sibling may answer before the start journal is durable.
        wait(lambda: c.processes.get(sibling.id).pid, "sibling started", 5)
        peer = c.processes.get(sibling.id)
        assert peer.state == "running" and peer.pid == int(text(root / "sibling.pid"))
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
            **options,
            request_id=str(uuid.uuid4()),
            cwd=str(work),
            leftover_children="keep" if fault == "keep" else "stop",
            **command,
        )
        accepted = c.processes.start(request)
        if invalid:
            before = None
        else:
            runner_pid, child_pid = map(
                int, wait(lambda: text(work / "suspended"), "gate").split()
            )
            runner = Process(runner_pid, stack)
            child = Process(child_pid, stack)
            assert parents()(child_pid) == runner_pid
            before = _observe(c, request, accepted)
            assert before["state"] == "accepted" and before["pid"] is None
            assert not runner.gone() and not child.gone()
            runner.kill()
        first = _observe(c, request, accepted)

        def completed():
            snapshot = _observe(c, request, accepted)
            return snapshot if snapshot["state"] == "finished" else None

        wait(completed, "gate settlement", 8)
        if not invalid:
            wait(runner.gone, "runner exit", 5)
        time.sleep(1)
        last = completed()
        assert last and last["started_at"] is None and last["pid"] is None
        challenge(root, "sibling")
        assert c.processes.get(sibling.id).state == "running"
        assert not peer_handle.gone() and not peer_runner.gone()
        result = dict(
            form=form,
            fault=fault,
            stage="invalid_job" if invalid else "assigned_suspended",
            detail=c.processes.get(accepted.id).detail,
            id=accepted.id,
            request_id=request.request_id,
            before=before,
            first=first,
            last=last,
            cleanup_ready=c.inspect().process_cleanup_ready,
            sibling_challenge=True,
            runner_gone=None if invalid else runner.gone(),
            child_alive=None if invalid else not child.gone(),
            tool_marker=(work / "tool.pid").exists(),
            final_marker=(work / "final").exists(),
        )
        print("PRE-TEARDOWN", json.dumps(result), flush=True)
        if result["child_alive"]:
            child.kill()
        if not invalid:
            wait(child.gone, "suspended child teardown", 5)
        c.processes.stop(sibling.id)
        wait(peer_handle.gone, "sibling teardown", 5)
        wait(peer_runner.gone, "sibling runner teardown", 5)
        result.update(
            observer_killed_child=bool(result["child_alive"]), teardown_verified=True
        )
        assert not result["tool_marker"] and not result["final_marker"]
        if invalid:
            assert last["outcome"] == "start_failed" and any(
                msg in result["detail"]
                for msg in ("attribute rejected", "creation rejected")
            )
        else:
            assert (
                last["outcome"] == "interrupted"
                and last["interrupt_reason"] == "runner_lost"
            )
        assert result["child_alive"] == (fault == "keep")
        return result


def run(agent_exe: Path, creds: Path, parent: Path):
    """Return observations before resume under a disposable watchdog job."""
    return [
        _trial(
            agent_exe.resolve(),
            creds.resolve(),
            parent.resolve() / f"gate-{form}-{fault}",
            form,
            fault,
        )
        for form in ("script", "executor")
        for fault in ("stop", "keep")
    ]
