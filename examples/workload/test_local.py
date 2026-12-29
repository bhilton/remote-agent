"""Run the standalone Go workload and evaluate its evidence without an agent."""

import json
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent


def test_local_workload(tmp_path: Path) -> None:
    """A pass requires real process, event and artifact evidence across languages."""
    binary = tmp_path / "executor.exe"
    subprocess.run(
        ["go", "build", "-o", binary, "./executor"], cwd=ROOT, check=True, timeout=180
    )
    output = tmp_path / "fresh attempt"
    run = subprocess.run(
        [
            sys.executable,
            "framework.py",
            "--executor",
            binary,
            "--workload",
            "workload.json",
            "--output-dir",
            output,
        ],
        cwd=ROOT,
        capture_output=True,
        check=False,
        timeout=60,
    )
    assert run.returncode == 0, (run.stdout, run.stderr)
    summary = json.loads(run.stdout)
    assert summary["exit_code"] == 0
    assert summary["workload_verdict"] == "passed"
    assert summary["evidence_complete"] is True
    assert (output / "artifacts/data.bin").read_bytes() == bytes(range(256)) * 32768
    lines = (output / "events.jsonl").read_bytes().splitlines()
    events = [json.loads(line) for line in lines]
    assert [e["sequence"] for e in events] == list(range(1, len(events) + 1))
    assert all(e["attempt_id"] == "example-001" for e in events)
    assert [
        e["payload"]["completed_bytes"] for e in events if e["type"] == "progress"
    ] == [i * 1024 * 1024 for i in range(1, 9)]
    assert events[-1]["type"] == "workload_finished"
