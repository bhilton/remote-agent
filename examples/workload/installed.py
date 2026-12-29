"""Exercise the remote example with the wheel installed by TestPythonClient."""

import sys
from pathlib import Path

import remote_agent
from framework import Progress, Workload, decode
from remote import RemoteResult, run_remote
from remote_agent import Client, VersionMismatchError


def main() -> None:
    """Check one native deployment and its independent local evidence."""
    url, directory, binary, scratch = sys.argv[1:]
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
        assert sum(isinstance(e, Progress) for e in events) == 8
        data = (local / "artifacts/data.bin").read_bytes()
        assert data == bytes(range(256)) * 32768


if __name__ == "__main__":
    main()
