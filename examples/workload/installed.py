"""Exercise the remote example with the wheel installed by TestPythonClient."""

import sys
from dataclasses import replace
from pathlib import Path
from time import monotonic

import remote_agent
from callbacks import LiveWindow
from disconnect import Device, Transition
from framework import Progress, Workload, WorkloadEvent, decode
from observer import Observer
from remote import RemoteResult, _run_prepared, run_remote
from remote_agent import (
    Client,
    Process,
    StartRequest,
    VersionMismatchError,
    new_request_id,
)


def _handoff(client: Client, target: Path, local: Path) -> None:
    """Finish a split record after retiring the live reader."""
    work = Workload("fixture", 3, 10)
    raw = Path("testdata/success.jsonl").read_bytes()
    lines = raw.splitlines(keepends=True)
    prefix = lines[0] + lines[1] + lines[2][:12]
    path = target / "events.jsonl"
    saved = local / "events.jsonl"
    local.mkdir()
    with Observer(client, work, path, saved) as observer:
        deadline = monotonic() + 15
        observer.follow(deadline)
        # This harness owns both sides. Append in place to retain file identity.
        path.write_bytes(prefix)
        while observer.offset < len(prefix):
            if not observer.receive(deadline):
                raise AssertionError("live prefix unavailable") from observer.live_error
        assert saved.read_bytes() == prefix
        assert [e.sequence for e in observer.events] == [1, 2]
        assert observer.events[1].payload == Progress(3, 3)
        observer.stop()
        with path.open("ab") as stream:
            stream.write(raw[len(prefix) :])
        complete = observer.drain(monotonic() + 15)
        assert complete
        assert observer.live_error is None
        assert [e.sequence for e in observer.events] == list(range(1, 9))
        assert all(e.attempt_id == work.attempt_id for e in observer.events)
        assert [e.phase for e in observer.events] == ["live"] * 2 + ["final"] * 6
    assert saved.read_bytes() == raw


def _gate(client: Client, root: Path, steps: list[str]) -> None:
    """Only a live callback using this client can release the process."""
    info = client.inspect()
    assert info.instance_id and info.process_containment
    work = Workload("fixture", 3, 10)
    window = LiveWindow(work.attempt_id)
    output, local = root / "gate", root / "saved"
    local.mkdir()
    (output / "artifacts").mkdir(parents=True)
    (output / "artifacts/data.bin").write_bytes(bytes(range(3)))
    raw = Path("testdata/success.jsonl").read_bytes()
    lines = raw.splitlines(keepends=True)
    prefix, suffix = root / "prefix", root / "suffix"
    device = Device(work.attempt_id)
    transition = Transition(work.attempt_id, "transition-003", "hibernate", 15)
    control = root / work.attempt_id / "control"
    control.mkdir(parents=True)
    marker = control / f"{transition.transition_id}.ack"
    prefix.write_bytes(b"".join(lines[:2]))
    suffix.write_bytes(b"".join(lines[2:]))
    request = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        timeout_seconds=30,
        argv=(
            *steps,
            f"hold:{output / 'events.jsonl'}",
            f"repeat:1:{prefix}",
            f"await:{marker}",
            f"repeat:1:{suffix}",
            "release:",
        ),
    )
    seen: list[WorkloadEvent] = []

    def publish(name: str) -> None:
        assert device.reserved and device.outage_allowed
        admitted = device.admit("sibling")
        assert not admitted
        client.files.write(str(control / name), b"")

    def deliver(event: WorkloadEvent) -> None:
        seen.append(event)
        # Only the fixture requests a transition. Progress supplies the timing.
        if isinstance(event.payload, Progress):
            granted = device.grant(transition, event, window, publish)
            assert granted
            # Simulate one missed health observation after publication.
            assert device.outage_allowed

    result = _run_prepared(
        client,
        work,
        request,
        output,
        local,
        expected_containment=info.process_containment,
        reconciliation_seconds=10,
        evidence_seconds=30,
        on_event=deliver,
        window=window,
    )
    assert result.success and not result.deadline_expired, result
    assert result.process and result.process.exit_code == 0 and marker.is_file()
    assert device.reserved
    current = client.inspect()
    original = client.processes.get(result.process.id)
    observed = result.process

    def recover(record: Process) -> bool:
        return device.recover(
            transition,
            info,
            current,
            assignment_verified=True,
            transition_verified=True,
            process_verified=record.id == observed.id
            and record.request_id == request.request_id
            and record.state == "finished"
            and record.outcome == observed.outcome
            and record.exit_code == observed.exit_code,
        )

    # Two exits can contradict each other even with the same outcome label.
    conflicting = recover(replace(original, exit_code=1))
    assert not conflicting and device.reserved
    recovered = recover(original)
    assert recovered and not device.reserved and not device.outage_allowed
    assert result.callbacks and result.callbacks.last_delivered_sequence == 8
    assert [e.sequence for e in seen] == list(range(1, 9))
    assert seen[1].phase == "live"
    assert (local / "events.jsonl").read_bytes() == raw


def main() -> None:
    """Check one native deployment and its independent local evidence."""
    url, directory, binary, scratch, *steps = sys.argv[1:]
    assert Path(remote_agent.__file__).is_relative_to(sys.prefix)
    root = Path(directory)
    target = Path(scratch) / "target root"
    target.mkdir()
    local = Path(scratch) / "collected evidence"
    description = Path("workload.json")
    work = Workload.load(description)
    with Client(
        url,
        ca=root / "agent-ca.crt",
        cert=root / "client.crt",
        key=root / "client.key",
    ) as client:
        info = client.inspect()
        boot, containment = info.boot_mode, info.process_containment
        assert boot and containment

        seen: list[WorkloadEvent] = []

        def attempt(version: str) -> RemoteResult:
            return run_remote(
                client=client,
                workload=description,
                executors={(info.os, info.arch): Path(binary)},
                remote_root=str(target),
                output_dir=local,
                expected_version=version,
                expected_boot_mode=boot,
                expected_containment=containment,
                timeout_seconds=30,
                on_event=seen.append,
            )

        try:
            attempt("wrong-version")
        except VersionMismatchError:
            pass
        else:
            raise AssertionError("accepted mismatched agent")
        assert not list(target.iterdir()) and not client.processes.list().processes
        result = attempt(info.version)
        assert result.success and not result.deadline_expired
        assert result.evidence_complete and result.workload_verdict == "passed"
        process = result.process
        assert process and process.outcome == "exited" and process.exit_code == 0
        page = client.processes.list()
        assert [p.id for p in page.processes] == [process.id] and not page.next
        assert process.request_id == result.request_id
        output = target / work.attempt_id / "output"
        raw = (local / "events.jsonl").read_bytes()
        assert raw == (output / "events.jsonl").read_bytes()
        events = list(decode([raw], work.attempt_id))
        assert result.callbacks and result.callbacks.complete
        assert [e.payload for e in seen] == events
        assert sum(isinstance(e, Progress) for e in events) == 8
        data = (local / "artifacts/data.bin").read_bytes()
        assert data == bytes(range(256)) * 32768
        _gate(client, Path(scratch), steps)
        _handoff(client, target, Path(scratch) / "handoff")


if __name__ == "__main__":
    main()
