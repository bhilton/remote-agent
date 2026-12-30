"""Qualify live recovery across replacement of the HTTPS agent."""

import sys
from pathlib import Path
from threading import Event
from unittest.mock import patch

from callbacks import LiveWindow
from framework import Measurement, Progress, Workload, WorkloadEvent, decode
from installed import installed_client
from remote import _run_prepared
from remote_agent import Client, Process, StartRequest, new_request_id


def _restart(client: Client, root: Path, steps: list[str]) -> None:
    before = client.inspect()
    assert before.instance_id and before.boot_id and before.boot_mode
    assert before.process_containment
    work = Workload("fixture", 3, 10)
    window = LiveWindow(work.attempt_id)
    output, local = root / "output", root / "saved"
    local.mkdir()
    (output / "artifacts").mkdir(parents=True)
    (output / "artifacts/data.bin").write_bytes(bytes(range(3)))
    raw = Path("testdata/success.jsonl").read_bytes()
    lines = raw.splitlines(keepends=True)
    (root / "prefix").write_bytes(b"".join(lines[:2]))
    (root / "middle").write_bytes(b"".join(lines[2:5]))
    (root / "suffix").write_bytes(b"".join(lines[5:]))
    finish = root / "finish"
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=before.instance_id,
        timeout_seconds=60,
        argv=(
            *steps,
            f"mark:{root / 'runs'}",
            f"hold:{output / 'events.jsonl'}",
            f"repeat:1:{root / 'prefix'}",
            f"await:{root / 'offline'}",
            f"repeat:1:{root / 'middle'}",
            f"mark:{root / 'written'}",
            f"await:{finish}",
            f"repeat:1:{root / 'suffix'}",
            "release:",
        ),
    )
    seen: list[WorkloadEvent] = []
    wait_ids: list[str] = []
    waiting = Event()
    wait = client.processes.wait

    def observe(process_id: str) -> Process:
        wait_ids.append(process_id)
        waiting.set()
        return wait(process_id)

    def deliver(event: WorkloadEvent) -> None:
        seen.append(event)
        if event.sequence == 2:
            assert event.phase == "live" and event.payload == Progress(3, 3)
            # Progress can arrive before the start response. The host may
            # replace the agent only once supervision knows the process ID.
            if not waiting.wait(15):
                raise AssertionError("supervision never started waiting")
            (root / "observing").touch()
        elif event.sequence == 5:
            assert event.phase == "live" and isinstance(event.payload, Measurement)
            current = client.inspect()
            assert current.instance_id and current.instance_id != before.instance_id
            assert current.boot_id == before.boot_id
            assert current.version == before.version
            assert (current.os, current.arch) == (before.os, before.arch)
            assert current.boot_mode == before.boot_mode
            assert current.process_containment == before.process_containment
            process = client.processes.get(wait_ids[0])
            assert process.id == wait_ids[0]
            assert process.request_id == request.request_id
            assert process.state == "running"
            if window.claim_until(event, 1) is None:
                raise AssertionError("live window unavailable")
            client.files.write(str(finish), b"")

    with patch.object(client.processes, "wait", observe):
        result = _run_prepared(
            client,
            work,
            request,
            output,
            local,
            expected_containment=before.process_containment,
            reconciliation_seconds=10,
            evidence_seconds=30,
            on_event=deliver,
            window=window,
        )
    assert result.success and not result.deadline_expired, result
    assert result.live_error is None and result.callbacks and result.callbacks.complete
    assert result.evidence_complete and result.workload_verdict == "passed"
    final = result.process
    assert final and final.state == "finished" and set(wait_ids) == {final.id}
    assert final.request_id == result.request_id == request.request_id
    assert final.outcome == "exited" and final.exit_code == 0 and finish.is_file()
    assert [e.sequence for e in seen] == list(range(1, 9))
    assert all(e.attempt_id == work.attempt_id for e in seen)
    assert [e.payload for e in seen] == list(decode([raw], work.attempt_id))
    assert (local / "events.jsonl").read_bytes() == raw
    assert (local / "artifacts/data.bin").read_bytes() == bytes(range(3))


def main() -> None:
    """Keep the installed client alive while the host replaces its agent."""
    url, directory, scratch, *steps = sys.argv[1:]
    with installed_client(url, Path(directory)) as client:
        _restart(client, Path(scratch), steps)


if __name__ == "__main__":
    main()
