"""Qualify workload failure reporting through the installed wheel."""

import json
import sys
from concurrent.futures import Future
from dataclasses import asdict
from pathlib import Path
from threading import Event
from time import monotonic, sleep
from unittest.mock import patch

import evidence
import supervision
from framework import Finished, Progress, Terminal, Workload, WorkloadEvent, decode
from installed import installed_client
from remote import _run_prepared
from remote_agent import Client, Process, RemoteAgentError, StartRequest, new_request_id


def _evidence(client: Client, root: Path, steps: list[str]) -> None:
    info = client.inspect()
    assert info.process_containment and info.instance_id
    work = Workload("fixture", 3, 10)
    success = Path("testdata/success.jsonl").read_bytes()
    timeout = Path("testdata/timeout.jsonl").read_bytes()
    crash = 0xC0000005 if sys.platform == "win32" else 137
    # Keep the lifecycle and JSON valid so only the intended check can fail.
    gap = success.replace(b'"sequence":8', b'"sequence":9')
    assert gap != success and success.endswith(b"\n")
    for name, raw, code in (
        ("crash", b"".join(success.splitlines(keepends=True)[:-1]), crash),
        ("gap", gap, 0),
        ("partial", success[:-1], 0),
        ("failure", b"".join(timeout.splitlines(keepends=True)[:-1]), 1),
    ):
        output, local = root / name, root / f"{name}-saved"
        output.mkdir()
        local.mkdir()
        if name != "failure":
            (output / "artifacts").mkdir()
            (output / "artifacts/data.bin").write_bytes(bytes(range(3)))
        source = root / f"{name}.jsonl"
        source.write_bytes(raw)
        request = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=info.instance_id,
            timeout_seconds=30,
            argv=(
                *steps,
                f"hold:{output / 'events.jsonl'}",
                f"repeat:1:{source}",
                "release:",
                "crash:" if name == "crash" else f"exit:{code}",
            ),
        )
        result = _run_prepared(
            client,
            work,
            request,
            output,
            local,
            expected_containment=info.process_containment,
            reconciliation_seconds=10,
            evidence_seconds=30,
            on_event=None,
        )
        process = result.process
        assert (
            process and process.state == "finished" and process.outcome == "exited"
        ), result
        assert process.request_id == request.request_id == result.request_id
        assert process.exit_code == result.exit_code == code, result
        assert not result.deadline_expired and result.error is None
        assert not result.success and not result.evidence_complete
        assert result.workload_verdict == (
            "failed" if name == "failure" else "indeterminate"
        )
        assert (local / "events.jsonl").read_bytes() == raw
        if name != "failure":
            assert (local / "artifacts/data.bin").read_bytes() == bytes(range(3))


def _deadline(client: Client, root: Path, steps: list[str]) -> None:
    info = client.inspect()
    assert info.instance_id and info.process_containment
    work = Workload("fixture", 3, 10)
    output, local = root / "deadline", root / "deadline-saved"
    output.mkdir()
    local.mkdir()
    prefix = root / "prefix"
    lines = Path("testdata/success.jsonl").read_bytes().splitlines(keepends=True)
    prefix.write_bytes(b"".join(lines[:2]))
    timeout = 60
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        timeout_seconds=timeout,
        grace_seconds=0,
        argv=(
            *steps,
            f"hold:{output / 'events.jsonl'}",
            f"repeat:1:{prefix}",
            "release:",
            f"await:{root / 'never'}",
        ),
    )
    progress = Event()
    wait = client.processes.wait
    running: Process | None = None
    failure: Exception | None = None
    offset = 0

    def deliver(event: WorkloadEvent) -> None:
        if event.phase == "live" and event.payload == Progress(3, 3):
            progress.set()

    def expire(process_id: str) -> Process:
        nonlocal running, failure, offset
        if offset:
            return wait(process_id)
        try:
            if not progress.wait(15):
                raise TimeoutError("no live progress before controller deadline")
            running = wait(process_id, timeout_seconds=0)
            return running
        except Exception as exc:
            # Supervision retries failed lookups in a worker. Surface the
            # original failure even if a later lookup succeeds.
            failure = exc
            raise RemoteAgentError(str(exc)) from exc
        finally:
            # Wake supervision with the lookup while its clock keeps ticking
            # through reconciliation. Leave the agent and observer clocks alone.
            offset = timeout

    with (
        patch.object(client.processes, "wait", expire),
        patch.object(supervision, "monotonic", lambda: monotonic() + offset),
    ):
        result = _run_prepared(
            client,
            work,
            request,
            output,
            local,
            expected_containment=info.process_containment,
            reconciliation_seconds=30,
            evidence_seconds=30,
            on_event=deliver,
        )
    if failure is not None:
        raise failure
    assert progress.is_set() and result.callbacks and result.callbacks.complete, result
    # Live progress proves execution. The runner can still be publishing
    # its start record when the agent answers this lookup.
    assert running and running.state in ("accepted", "running")
    assert result.deadline_expired and result.error is None, result
    assert (
        result.process and result.request_id == request.request_id == running.request_id
    )
    assert result.observed_stop == result.process.stop
    for process in (result.process, client.processes.get(running.id)):
        assert process.id == running.id and process.request_id == request.request_id
        assert process.state == "finished" and process.outcome == "stopped"
        assert process.stop and process.stop.reason == "client"
        assert process.stop.forced and process.exit_code is None
    assert result.exit_code is None
    assert not result.success and not result.evidence_complete
    assert result.workload_verdict == "indeterminate"


def _matching_ids(client: Client, request_id: str) -> list[str]:
    # A page can be empty even when it has a continuation.
    matches: list[str] = []
    after = None
    while True:
        page = client.processes.list(limit=2, after=after)
        matches.extend(p.id for p in page.processes if p.request_id == request_id)
        after = page.next
        if after is None:
            return matches


def _delayed_start(client: Client, root: Path, steps: list[str]) -> None:
    info = client.inspect()
    assert info.instance_id and info.process_containment
    marker = root / "late-start"
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        timeout_seconds=3,
        argv=(*steps, f"mark:{marker}"),
    )
    start = client.processes.start
    release = Event()
    completed: Future[None] = Future()

    def hold(original: StartRequest) -> Process:
        try:
            if not release.wait(30):
                raise TimeoutError("start was never released")
            process = start(original)
        except Exception as exc:
            completed.set_exception(exc)
            raise RemoteAgentError(str(exc)) from exc
        completed.set_result(None)
        return process

    with patch.object(client.processes, "start", side_effect=hold) as submit:
        try:
            result = _run_prepared(
                client,
                Workload("fixture", 3, 10),
                request,
                root / "late-output",
                root / "late-saved",
                expected_containment=info.process_containment,
                reconciliation_seconds=0.1,
                evidence_seconds=30,
                on_event=None,
            )
            assert result.request_id == request.request_id
            assert result.deadline_expired and result.error, result
            assert result.process is None and result.cleanup is None
            assert result.exit_code is None
            assert not result.success and not result.evidence_complete
            assert result.workload_verdict == "indeterminate"
            original = asdict(result)
            submit.assert_called_once_with(request)
            assert not completed.done()
            assert not _matching_ids(client, result.request_id)
            assert not marker.exists()
        finally:
            release.set()
            if submit.called:
                completed.result(timeout=30)

        # A retry could return the retained record without another marker.
        # Recover using only the ID that survived the controller deadline.
        (process_id,) = _matching_ids(client, result.request_id)
        final = client.processes.wait(process_id)
        assert final.id == process_id and final.request_id == result.request_id
        assert final.state == "finished" and final.outcome == "exited"
        assert final.exit_code == 0 and final.stop is None
        assert marker.read_bytes() == b"run\n"
        submit.assert_called_once_with(request)
        assert asdict(result) == original


def _timeout(url: str, credentials: Path, binary: Path, root: Path) -> None:
    root.mkdir()
    work = Workload("timeout", 8 * 1024 * 1024, 1)
    (root / "workload.json").write_text(json.dumps(asdict(work)), encoding="utf-8")
    launcher = Path(__file__).with_name("timeout_launcher.py").resolve()
    with installed_client(url, credentials) as client:
        instance = client.inspect().instance_id
        assert instance
        request = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            timeout_seconds=60,
            argv=(sys.executable, "-I", str(launcher), str(binary), str(root)),
        )
        started = client.processes.start(request)

    # Both markers are local to this harness. No client is open during execution.
    (root / "release").touch()
    deadline = monotonic() + 30
    while not (root / "done").exists():
        if monotonic() >= deadline:
            raise TimeoutError("executor did not finish while disconnected")
        sleep(0.02)

    output, local = root / "output", root / "saved"
    local.mkdir()
    with installed_client(url, credentials) as reader:
        final = reader.processes.wait(started.id)
        assert final.id == started.id
        assert final.request_id == started.request_id == request.request_id
        assert final.state == "finished" and final.outcome == "exited"
        assert final.stop is None and final.exit_code == 1
        result = evidence.collect(
            reader, work, output, local, final.exit_code, timeout_seconds=30
        )
    assert result.exit_code == final.exit_code
    assert result.workload_verdict == "failed" and result.evidence_complete, result
    raw = (local / "events.jsonl").read_bytes()
    assert raw == (output / "events.jsonl").read_bytes()
    events = list(decode([raw], work.attempt_id))
    assert events[-2:] == [Finished("write", "timed_out"), Terminal("timed_out")]


def main() -> None:
    """Run the failure scenarios on the harness agent."""
    url, credentials, binary, scratch, *steps = sys.argv[1:]
    with installed_client(url, Path(credentials)) as client:
        _evidence(client, Path(scratch), steps)
        _deadline(client, Path(scratch), steps)
        _delayed_start(client, Path(scratch), steps)
    _timeout(
        url,
        Path(credentials),
        Path(binary).resolve(),
        Path(scratch).resolve() / "timeout",
    )


if __name__ == "__main__":
    main()
