"""Check a local installation and recover a deliberately lost start reply."""

import argparse
import json
import os
import platform
import sys
import time
from pathlib import Path

import remote_agent
from remote_agent import (
    AgentConnectionError,
    AgentTimeoutError,
    CapturedOutput,
    Client,
    Process,
    StartRequest,
    TLSError,
    new_request_id,
)


def _listener(pid: int) -> tuple[str, str]:
    path = Path("state/agent/listen.json")
    deadline = time.monotonic() + 15
    while True:
        try:
            listener = json.loads(path.read_text(encoding="utf-8"))
            break
        except (FileNotFoundError, PermissionError) as exc:
            # Windows rename can expose the name while holding delete access.
            # Opening through the C runtime can lose the sharing violation code.
            if isinstance(exc, PermissionError):
                code = getattr(exc, "winerror", None)
                if code != 32 and not (sys.platform == "win32" and code is None):
                    raise
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.1)

    if pid <= 0 or listener["pid"] != pid:
        raise RuntimeError(f"Expected listener for PID {pid}")
    address = listener["address"]
    host, _, port = address.partition(":")
    if host != "127.0.0.1" or not port.isdecimal() or not 1 <= int(port) <= 65535:
        raise RuntimeError("Expected a loopback listener on 127.0.0.1")
    return address, listener["started_at"]


_CREDENTIALS = Path("credentials/controller")
_FOREIGN = Path("foreign/controller")


def _client(
    address: str,
    *,
    read_timeout: int = 30,
    trust: Path = _CREDENTIALS,
    identity: Path = _CREDENTIALS,
) -> Client:
    return Client(
        f"https://{address}",
        ca=trust / "agent-ca.crt",
        cert=identity / "client.crt",
        key=identity / "client.key",
        read_timeout=read_timeout,
    )


def _expect_rejection(client: Client) -> None:
    try:
        client.inspect()
    except TLSError:
        return
    raise RuntimeError("Inspection succeeded with untrusted credentials")


def _reject_foreign_client(address: str) -> None:
    # Windows can deliver a reset before the server's TLS alert. A reset
    # proves nothing, so try a fresh handshake and still require a TLS error.
    attempts = 3 if sys.platform == "win32" else 1
    for attempt in range(1, attempts + 1):
        with _client(address, identity=_FOREIGN) as wrong_client:
            try:
                _expect_rejection(wrong_client)
                return
            except AgentConnectionError:
                if attempt == attempts:
                    raise


def _inspect(
    agent: Client,
    version: str,
    started_at: str,
    user: str,
    elevated: bool,
    containment: str,
) -> str:
    info = agent.inspect()
    agent.require_version(info, version)
    system = platform.system().lower()
    arch = {
        ("linux", "x86_64"): "amd64",
        ("linux", "aarch64"): "arm64",
        ("windows", "amd64"): "amd64",
    }.get((system, platform.machine().lower()))
    if info.os != system or info.arch != arch:
        raise RuntimeError(f"Unexpected platform {info.os}/{info.arch}")
    if not info.instance_id or not info.started_at or info.started_at != started_at:
        raise RuntimeError("Cannot identify the agent from listen.json")
    actual_user = info.user
    if system == "windows" and actual_user:
        actual_user, user = actual_user.casefold(), user.casefold()
    if actual_user != user or info.elevated is not elevated:
        raise RuntimeError("Unexpected agent account or elevation")
    if info.developer_mode is not False or info.process_containment != containment:
        raise RuntimeError(f"Expected normal mode with {containment} containment")
    if not (
        info.request_index_complete
        and info.process_containment_available
        and info.process_cleanup_ready
    ):
        raise RuntimeError("Request index, containment or cleanup is not ready")
    return info.instance_id


def _check_result(
    agent: Client, process: Process, stdout: bytes, stderr: bytes, containment: str
) -> None:
    if (process.state, process.outcome, process.exit_code) != ("finished", "exited", 0):
        raise RuntimeError(f"Command {process.id} failed or did not finish")
    if process.stdout != CapturedOutput(size=len(stdout), data=stdout, more=False):
        raise RuntimeError(f"Unexpected stdout for {process.id}")
    if process.stderr != CapturedOutput(size=len(stderr), data=stderr, more=False):
        raise RuntimeError(f"Unexpected stderr for {process.id}")

    if containment == "job_object":
        return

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


def _recover(agent: Client, address: str, instance: str, containment: str) -> None:
    request_id = new_request_id()
    marker = Path.cwd() / f"execution-{request_id}"
    request = StartRequest(
        request_id=request_id,
        expected_instance_id=instance,
        argv=(
            sys.executable,
            "-I",
            "-c",
            "import sys, time\n"
            "with open(sys.argv[1], 'ab') as marker:\n"
            "    marker.write(b'started\\n')\n"
            "time.sleep(4)\n"
            "sys.stdout.buffer.write(b'recovered\\n')",
            str(marker),
        ),
        timeout_seconds=15,
    )
    with _client(address, read_timeout=1) as impatient:
        try:
            impatient.processes.start(request, wait_seconds=10)
        except AgentTimeoutError:
            print(f"Timed out waiting for request {request_id}")
        else:
            raise RuntimeError("Expected the submission reply to time out")

    # On a busy host the read can time out before the command writes the marker.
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
    _check_result(agent, recovered, b"recovered\n", b"", containment)
    if marker.read_bytes() != b"started\n":
        raise RuntimeError("Execution marker changed during recovery")
    print(f"Recovered process {original} with one execution recorded in {marker}")


def main() -> None:
    """Verify the release pair, command execution and same-instance replay."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    parser.add_argument("--pid", required=True, type=int)
    windows = sys.platform == "win32"
    if windows:
        parser.add_argument("--user", required=True)
        parser.add_argument(
            "--elevated", required=True, type=str.lower, choices=("true", "false")
        )
    args = parser.parse_args()
    if sys.platform == "win32":
        user = args.user
    else:
        import pwd

        # LOGNAME can still name the login account after switching users.
        user = pwd.getpwuid(os.geteuid()).pw_name
    elevated = windows and args.elevated == "true"
    containment = "job_object" if windows else "cgroup"
    version = args.version
    if remote_agent.__version__ != version:
        parser.error(f"Expected client {version}, found {remote_agent.__version__}")
    address, started_at = _listener(args.pid)

    # Change one side of trust at a time and force a new handshake each time.
    with _client(address, trust=_FOREIGN) as wrong_ca:
        _expect_rejection(wrong_ca)
    _reject_foreign_client(address)
    with _client(address) as agent:
        instance = _inspect(agent, version, started_at, user, elevated, containment)
        print(f"Client and agent {version} ready on {address} ({containment})")
        request = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            argv=(
                sys.executable,
                "-I",
                "-c",
                "import sys\n"
                "sys.stdout.buffer.write(b'ready\\n')\n"
                "sys.stderr.buffer.write(b'diagnostic\\n')",
            ),
            timeout_seconds=15,
        )
        result = agent.processes.start(request, wait_seconds=10, include_output=True)
        _check_result(agent, result, b"ready\n", b"diagnostic\n", containment)
        print(f"Verified exit status and both output streams for {result.id}")
        _recover(agent, address, instance, containment)
        if (
            _inspect(agent, version, started_at, user, elevated, containment)
            != instance
        ):
            raise RuntimeError("Agent changed during verification")
        print("Installation verified")


if __name__ == "__main__":
    main()
