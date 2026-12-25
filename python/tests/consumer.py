"""Exercise the installed wheel in an isolated downstream application."""

import json
import sys
from dataclasses import asdict
from importlib.metadata import version
from pathlib import Path
from typing import assert_type

import remote_agent
from remote_agent import (
    AgentInfo,
    Client,
    TLSError,
    TransportError,
    VersionMismatchError,
)


def main() -> None:
    """Inspect the assigned agent and verify public types and failures."""
    url, directory, mode = sys.argv[1:]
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
        read_timeout=5,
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
        print(json.dumps({k: v for k, v in asdict(info).items() if v is not None}))


if __name__ == "__main__":
    main()
