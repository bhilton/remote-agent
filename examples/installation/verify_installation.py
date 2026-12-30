"""Check a local Linux installation and recover a deliberately lost start reply."""

import argparse
import getpass
import json
import platform
import time
from pathlib import Path

import remote_agent
from remote_agent import (
    AgentTimeoutError,
    CapturedOutput,
    Client,
    Process,
    StartRequest,
    new_request_id,
)


def _client(address: str, read_timeout: int = 30) -> Client:
    credentials = Path("credentials/controller")
    return Client(
        f"https://{address}",
        ca=credentials / "agent-ca.crt",
        cert=credentials / "client.crt",
        key=credentials / "client.key",
        read_timeout=read_timeout,
    )


def _inspect(agent: Client, version: str, started_at: str) -> str:
    info = agent.inspect()
    agent.require_version(info, version)
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    if info.os != "linux" or info.arch != arch:
        raise RuntimeError(f"Unexpected platform {info.os}/{info.arch}")
    if not info.instance_id or not info.started_at or info.started_at != started_at:
        raise RuntimeError("Cannot identify the agent from listen.json")
    if info.user != getpass.getuser() or info.elevated is not False:
        raise RuntimeError("Expected the agent to run as the current ordinary user")
    if info.developer_mode is not False or info.process_containment != "cgroup":
        raise RuntimeError("Expected normal mode with cgroup containment")
    if not (
        info.request_index_complete
        and info.process_containment_available
        and info.process_cleanup_ready
    ):
        raise RuntimeError("Request index, containment or cleanup is not ready")
    return info.instance_id


def _check_result(
    agent: Client, process: Process, stdout: bytes, stderr: bytes
) -> None:
    if (process.state, process.outcome, process.exit_code) != ("finished", "exited", 0):
        raise RuntimeError(f"Command {process.id} failed or did not finish")
    if process.stdout != CapturedOutput(size=len(stdout), data=stdout, more=False):
        raise RuntimeError(f"Unexpected stdout for {process.id}")
    if process.stderr != CapturedOutput(size=len(stderr), data=stderr, more=False):
        raise RuntimeError(f"Unexpected stderr for {process.id}")

    # The final outcome can be published before the cgroup is confirmed empty.
    deadline = time.monotonic() + 5
    while process.cleanup == "unconfirmed" and time.monotonic() < deadline:
        time.sleep(0.1)
        process = agent.processes.get(process.id)
    if process.cleanup != "confirmed":
        raise RuntimeError(f"Cleanup not confirmed for {process.id}")


def _listed_id(agent: Client, request_id: str) -> str:
    matches: list[str] = []
    after = None
    while True:
        page = agent.processes.list(after=after)
        matches.extend(p.id for p in page.processes if p.request_id == request_id)
        after = page.next
        if not after:
            break
    if len(matches) != 1:
        raise RuntimeError(f"Expected one process for request {request_id}")
    return matches[0]


def _recover(agent: Client, address: str, instance: str) -> None:
    request_id = new_request_id()
    marker = Path.cwd() / f"execution-{request_id}"
    request = StartRequest(
        request_id=request_id,
        expected_instance_id=instance,
        script='echo started >> "$MARKER" && sleep 4 && echo recovered',
        env={"MARKER": str(marker)},
        timeout_seconds=15,
    )
    with _client(address, read_timeout=1) as impatient:
        try:
            impatient.processes.start(request, wait_seconds=10)
        except AgentTimeoutError:
            print(f"Timed out waiting for request {request_id}")
        else:
            raise RuntimeError("Expected the submission reply to time out")

    # On a busy host the read can time out before the shell writes the marker.
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline and not (
        marker.exists() and marker.stat().st_size
    ):
        time.sleep(0.1)
    # Without independent evidence, a repeat might be the first execution.
    if not marker.exists() or marker.read_bytes() != b"started\n":
        raise RuntimeError("Expected one execution before recovery")
    original = _listed_id(agent, request_id)
    if agent.inspect().instance_id != instance:
        raise RuntimeError("Agent changed before recovery")
    print(f"Observed process {original} and one execution before replay")

    recovered = agent.processes.start(request, wait_seconds=10, include_output=True)
    if recovered.id != original:
        raise RuntimeError("Replay returned a different process")
    _check_result(agent, recovered, b"recovered\n", b"")
    if marker.read_bytes() != b"started\n":
        raise RuntimeError("Execution marker changed during recovery")
    print(f"Recovered process {original} with one execution recorded in {marker}")


def main() -> None:
    """Verify the release pair, command execution and same-instance replay."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    version = parser.parse_args().version
    if remote_agent.__version__ != version:
        parser.error(f"Expected client {version}, found {remote_agent.__version__}")
    listener = json.loads(Path("state/agent/listen.json").read_text())
    address = listener["address"]
    host, _, port = address.partition(":")
    if host != "127.0.0.1" or not port.isdecimal() or not 1 <= int(port) <= 65535:
        raise RuntimeError("Expected a loopback listener on 127.0.0.1")

    with _client(address) as agent:
        instance = _inspect(agent, version, listener["started_at"])
        print(f"Client and agent {version} ready on {address} with cgroup containment")
        request = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            script="echo ready && echo diagnostic >&2",
            timeout_seconds=15,
        )
        result = agent.processes.start(request, wait_seconds=10, include_output=True)
        _check_result(agent, result, b"ready\n", b"diagnostic\n")
        print(f"Verified exit status and both output streams for {result.id}")
        _recover(agent, address, instance)
        if _inspect(agent, version, listener["started_at"]) != instance:
            raise RuntimeError("Agent changed during verification")
        print("Installation verified")


if __name__ == "__main__":
    main()
