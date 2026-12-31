"""Probe in-flight starts across controller expiry. Run at the source root.

PYTHONPATH=examples/workload .venv/bin/python path/to/delayed.py

Requires the workspace Python environment, Go, and /usr/bin/touch. The
controller is the real workload example with a split-body HTTP adapter
for a loopback developer agent. The SDK's HTTPS transport is not exercised.
"""

import http.client
import json
import subprocess
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path
from threading import Event
from unittest.mock import Mock

from remote_agent import StartRequest
from supervision import supervise


def get(address, path):
    """Fetch one complete snapshot through a separate connection."""
    conn = http.client.HTTPConnection(address, timeout=4)
    try:
        conn.request("GET", "/v1/" + path)
        reply = conn.getresponse()
        data = reply.read()
        assert reply.status == 200, (reply.status, data)
        return json.loads(data)
    finally:
        conn.close()


@contextmanager
def serve(root):
    """Start a new serving instance on the same retained state."""
    agent = subprocess.Popen(
        [root / "remote-agent", "serve", "--dev", "--config", root / "config.json"],
        stderr=subprocess.DEVNULL,
    )
    try:
        ready = root / "state" / "agent" / "listen.json"
        for _ in range(500):
            if ready.exists():
                record = json.loads(ready.read_text())
                if record["pid"] == agent.pid:
                    break
            assert agent.poll() is None
            time.sleep(0.01)
        else:
            raise TimeoutError("agent did not start")
        address = record["address"]
        info = get(address, "agent")
        assert info["started_at"] == record["started_at"]
        yield address, info["instance_id"]
    finally:
        agent.terminate()
        agent.wait(5)


def body(req):
    """Serialize only the fields used by this experiment."""
    return json.dumps(
        dict(
            argv=list(req.argv),
            request_id=req.request_id,
            expected_instance_id=req.expected_instance_id,
            timeout_seconds=req.timeout_seconds,
        )
    ).encode()


def probe(root):
    """Compare a delayed first submission with a stale, unaccepted request."""
    marker, control = root / "marker", root / "control"
    with serve(root) as (address, instance):
        request = StartRequest(
            request_id="late",
            argv=["/usr/bin/touch", str(marker)],
            expected_instance_id=instance,
            timeout_seconds=1,
        )
        # A retained ID would test replay instead of first execution.
        stale = body(
            StartRequest(
                request_id="stale",
                argv=["/usr/bin/touch", str(control)],
                expected_instance_id=instance,
                timeout_seconds=1,
            )
        )
        gate, partial, reply = Event(), Event(), Event()
        result = []

        def submit(req):
            data = body(req)
            conn = http.client.HTTPConnection(address, timeout=5)
            try:
                conn.putrequest("POST", "/v1/processes?wait=finished&timeout=2")
                conn.putheader("Content-Type", "application/json")
                conn.putheader("Content-Length", str(len(data)))
                conn.endheaders(data[:-1])
                partial.set()
                assert gate.wait(10)
                conn.send(data[-1:])
                response = conn.getresponse()
                result.append((response.status, json.loads(response.read())))
            finally:
                conn.close()
                reply.set()
            # The observation loop has returned and never reads this reply.
            return Mock(state="finished")

        adapter = Mock()
        adapter.processes.start.side_effect = submit
        begin = time.monotonic()
        observed = supervise(adapter, request, reconciliation_seconds=0.2)
        elapsed = round(time.monotonic() - begin, 3)
        try:
            listed = get(address, "processes")
            ready = get(address, "agent")["process_cleanup_ready"]
            print(
                "elapsed",
                elapsed,
                observed,
                "partial",
                partial.is_set(),
                "marker",
                marker.exists(),
                "processes",
                listed,
                "ready",
                ready,
            )
            assert (
                partial.is_set()
                and observed.deadline_expired
                and observed.process is None
            )
            assert ready and not marker.exists() and not listed["processes"]
        finally:
            gate.set()
            assert reply.wait(6)
        status, proc = result[0]
        print(
            "after release",
            status,
            proc.get("state"),
            proc.get("exit_code"),
            "marker",
            marker.exists(),
            "stops",
            adapter.processes.stop.call_count,
        )
        assert marker.exists() and status == 201 and proc["exit_code"] == 0
        adapter.processes.stop.assert_not_called()
        adapter.processes.start.assert_called_once()
    with serve(root) as (address, replacement):
        assert instance != replacement
        conn = http.client.HTTPConnection(address, timeout=5)
        try:
            conn.request(
                "POST", "/v1/processes", stale, {"Content-Type": "application/json"}
            )
            response = conn.getresponse()
            failure = json.loads(response.read())
            print("stale control", response.status, failure, "marker", control.exists())
            assert response.status == 409 and "agent_instance_changed" in json.dumps(
                failure
            )
            assert not control.exists()
        finally:
            conn.close()


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Requires enabled assertions")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        subprocess.run(
            ["go", "build", "-o", root / "remote-agent", "./cmd/remote-agent"],
            check=True,
        )
        (root / "config.json").write_text(
            json.dumps(dict(listen="127.0.0.1:0", state_dir=str(root / "state")))
        )
        probe(root)
