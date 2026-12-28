"""Exercise the installed wheel in an isolated downstream application."""

import json
import sys
from concurrent.futures import ThreadPoolExecutor
from dataclasses import asdict
from importlib.metadata import version
from pathlib import Path
from threading import Barrier
from typing import assert_type

import remote_agent
from remote_agent import (
    AgentError,
    AgentInfo,
    Capture,
    Client,
    Process,
    StartRequest,
    TLSError,
    TransportError,
    VersionMismatchError,
    new_request_id,
)


def _commands(agent: Client, instance: str, steps: list[str], root: Path) -> None:
    commands = agent.processes

    def request(*args: str) -> StartRequest:
        return StartRequest(
            request_id=new_request_id(),
            expected_instance_id=instance,
            argv=[*steps, *args],
        )

    short = commands.start(
        request("bytes:", "err:problem", "exit:7"), wait_seconds=15, include_output=True
    )
    assert short.outcome == "exited" and short.exit_code == 7
    assert short.stdout and short.stdout.data == bytes(range(256))
    assert short.stderr and short.stderr.data == b"problem"
    assert short.stdout.more is False and short.stderr.more is False

    gate = root / "release"
    original = request(f"await:{gate}", "bytes:", "err:problem", "exit:7")
    first = assert_type(commands.start(original), Process)
    try:
        assert first.request_id == original.request_id
        assert commands.wait(first.id, timeout_seconds=0).state != "finished"
        assert commands.get(first.id).outcome is None
    finally:
        gate.touch()
    result = assert_type(commands.wait(first.id, timeout_seconds=15), Process)
    assert result.outcome == "exited" and result.exit_code == 7
    assert result.stdout and result.stdout.data is None
    replay = commands.start(original, wait_seconds=0, include_output=True)
    assert replay.id == first.id
    assert replay.stdout and replay.stdout.data == bytes(range(256))
    assert replay.stderr and replay.stderr.data == b"problem"

    script = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        script="exit 0",
        capture=Capture(stdout="discard", stderr="discard"),
    )
    done = commands.start(script, wait_seconds=15, include_output=True)
    assert done.exit_code == 0 and done.stdout is None and done.stderr is None
    missing = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[str(root / "missing")],
    )
    assert commands.start(missing, wait_seconds=15).outcome == "start_failed"

    # Bound the wait on the target even if the client disconnects.
    deadline = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=instance,
        argv=[*steps, f"await:{root / 'never'}"],
        timeout_seconds=1,
        grace_seconds=0,
    )
    timed = commands.start(deadline, wait_seconds=15)
    assert (
        timed.outcome == "timed_out" and timed.stop and timed.stop.reason == "timeout"
    )

    for rid, expected, code in (
        (original.request_id, instance, "request_id_reused"),
        (new_request_id(), "different", "agent_instance_changed"),
    ):
        try:
            commands.start(
                StartRequest(
                    request_id=rid, expected_instance_id=expected, script="exit 1"
                )
            )
        except AgentError as exc:
            assert (exc.status, exc.code) == (409, code)
        else:
            raise AssertionError(f"expected {code}")


def main() -> None:
    """Exercise inspection and command execution through public types."""
    url, directory, mode, *steps = sys.argv[1:]
    root = Path(directory)
    assert Path(remote_agent.__file__).is_relative_to(sys.prefix)
    assert remote_agent.__version__ == version("remote-agent-client")
    ca = "client-ca.crt" if mode == "untrusted" else "agent-ca.crt"
    with Client(
        url,
        ca=root / ca,
        cert=root / "client.crt",
        key=root / "client.key",
        connect_timeout=3,
        read_timeout=30 if mode == "commands" else 5,
    ) as agent:
        try:
            info = assert_type(agent.inspect(), AgentInfo)
        except TLSError:
            if mode == "untrusted":
                return
            raise
        except TransportError:
            if mode == "offline":
                return
            raise
        if mode == "commands":
            assert info.instance_id
            _commands(agent, info.instance_id, steps, root)
            return
        assert mode == "inspect"
        assert_type(info.version, str)
        assert_type(info.process_cleanup_ready, bool | None)
        agent.require_version(info, info.version)
        try:
            agent.require_version(info, "different")
        except VersionMismatchError as error:
            assert (error.expected, error.actual) == ("different", info.version)
        else:
            raise AssertionError("accepted a different release")

        # A failed version check must leave inspection available to all workers.
        ready = Barrier(2, timeout=5)

        def inspect() -> AgentInfo:
            ready.wait()
            return agent.inspect()

        with ThreadPoolExecutor(max_workers=2) as pool:
            inspections = [pool.submit(inspect) for _ in range(2)]
            for future in inspections:
                assert future.result() == info
        print(json.dumps({k: v for k, v in asdict(info).items() if v is not None}))


if __name__ == "__main__":
    main()
