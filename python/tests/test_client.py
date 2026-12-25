"""Check one-shot inspection and the framework's explicit release check."""

import pickle
from pathlib import Path
from unittest.mock import patch

import pytest

from remote_agent import AgentError, Client, VersionMismatchError


def test_version_check() -> None:
    """Compare exact pins without another inspection, even after a mismatch."""
    with patch("remote_agent.client.Transport", autospec=True) as transport:
        peer = transport.return_value
        peer.inspect.return_value = {
            "version": "1.0.0",
            "os": "windows",
            "arch": "amd64",
        }
        with Client(
            "https://localhost", ca=Path("ca"), cert=Path("cert"), key=Path("key")
        ) as agent:
            info = agent.inspect()
            assert info.instance_id is None
            with pytest.raises(VersionMismatchError) as caught:
                agent.require_version(info, "1.0")
            assert caught.value.expected == "1.0"
            assert caught.value.actual == "1.0.0"
            agent.require_version(info, "1.0.0")
            peer.inspect.assert_called_once_with()
            peer.inspect.return_value = {"version": "2", "os": "linux", "arch": "amd64"}
            assert agent.inspect().version == "2"
        peer.close.assert_called_once_with()


@pytest.mark.parametrize(
    "error",
    [
        AgentError(409, "agent_instance_changed", "changed"),
        VersionMismatchError("1", "2"),
    ],
)
def test_worker_error(error: AgentError | VersionMismatchError) -> None:
    """A process pool must be able to return a structured failure to its parent."""
    received = pickle.loads(pickle.dumps(error))
    assert type(received) is type(error)
    assert vars(received) == vars(error)
    assert str(received) == str(error)
