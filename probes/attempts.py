"""Run with the installed client and example modules on PYTHONPATH."""

import json
import sys
from pathlib import Path
from uuid import uuid4

from remote import run_remote
from remote_agent import Client

if not __debug__:
    raise SystemExit("Requires enabled assertions")

root = Path(sys.argv[1])
with Client(
    sys.argv[2], ca=root / "ca.crt", cert=root / "client.crt", key=root / "client.key"
) as client:
    for index in range(20):
        attempt = uuid4().hex
        spec = root / (attempt + ".json")
        spec.write_text(
            json.dumps(
                dict(
                    attempt_id=attempt,
                    bytes_to_write=4096,
                    operation_timeout_seconds=10,
                )
            )
        )
        live = index % 2 == 1
        result = run_remote(
            client=client,
            workload=spec,
            executors={("linux", "arm64"): root / "executor"},
            remote_root=sys.argv[3],
            output_dir=root / attempt,
            expected_version="0.0.0-dev",
            expected_boot_mode="normal",
            expected_containment="cgroup",
            timeout_seconds=15,
            on_event=(lambda _: None) if live else None,
        )
        p = result.process
        assert p and p.exit_code == 0 and p.outcome == "exited"
        assert (
            result.workload_verdict == "passed"
            and result.evidence_complete
            and not result.deadline_expired
            and not result.error
            and not result.live_error
        )
        assert not live or result.callbacks.complete
        after = client.processes.get(p.id)
        assert after.request_id == result.request_id
        print(
            index,
            "live" if live else "final",
            p.cleanup,
            after.cleanup,
            result.success,
            flush=True,
        )
