"""Exercise independent file observations through the HTTPS transport."""

import json
from dataclasses import FrozenInstanceError
from io import BytesIO
from pathlib import Path
from unittest.mock import MagicMock

import pytest
from urllib3 import HTTPResponse

import remote_agent
from remote_agent import AgentError, Client, ConfigurationError, ProtocolError

_TIME = "2026-12-20T01:02:03.123456789Z"
_STAT = {"path": "/a", "type": "file", "size": 3, "modified_at": _TIME}
_SUM = {"path": "/a", "size": 4, "sha256": "ab" * 32}


def _reply(body: object, status: int = 200) -> HTTPResponse:
    return HTTPResponse(
        body=BytesIO(json.dumps(body).encode()), status=status, preload_content=False
    )


def test_stat(client: Client, send: MagicMock) -> None:
    """Only the target interprets separators, dot segments and literal escapes."""
    send.return_value = _reply(
        {**_STAT, "path": "/雪 +#%2F&?=", "mode": "0640", "new": 0}
    )
    info = client.files.stat("/x//.././雪 +#%2F&?=")
    send.assert_called_once()
    assert send.call_args.args == (
        "GET",
        "/v1/files/stat?path=%2Fx%2F%2F..%2F.%2F%E9%9B%AA%20%2B%23%252F%26%3F%3D",
    )
    assert info == remote_agent.FileInfo(
        path="/雪 +#%2F&?=", type="file", size=3, modified_at=_TIME, mode="0640"
    )
    with pytest.raises(FrozenInstanceError):
        info.mode = None  # type: ignore[misc]


@pytest.mark.parametrize("kind", ["directory", "other"])
def test_nonfile(client: Client, send: MagicMock, kind: str) -> None:
    """Windows can omit permissions and use a different separator."""
    send.return_value = _reply({**_STAT, "type": kind, "size": 0, "path": r"C:\a"})
    info = client.files.stat("C:/a")
    assert info.path == r"C:\a" and info.mode is None and info.type == kind


def test_space(client: Client, send: MagicMock) -> None:
    """Counts are independent observations and can exceed signed int64."""
    total = 2**64 - 1
    send.side_effect = [
        _reply({"total_bytes": total, "available_bytes": count, "new": True})
        for count in (0, total + 1)
    ]
    for count in (0, total + 1):
        space = client.files.space(r"\\host\share")
        assert send.call_args.args == ("GET", "/v1/files/space?path=%5C%5Chost%5Cshare")
        assert space == remote_agent.FilesystemSpace(
            total_bytes=total, available_bytes=count
        )
    assert send.call_count == 2
    with pytest.raises(FrozenInstanceError):
        space.total_bytes = 0  # type: ignore[misc]


def test_checksum(client: Client, send: MagicMock) -> None:
    """Use the byte count from the checksum read, even after a different stat."""
    send.side_effect = [_reply(_STAT), _reply({**_SUM, "new": None})]
    assert client.files.stat("/./a").size == 3
    checksum = client.files.checksum("/./a")
    assert send.call_count == 2
    assert send.call_args.args == ("GET", "/v1/files/checksum?path=%2F.%2Fa")
    assert send.call_args.kwargs["retries"] is False
    assert checksum == remote_agent.FileChecksum(path="/a", size=4, sha256="ab" * 32)
    with pytest.raises(FrozenInstanceError):
        checksum.size = 0  # type: ignore[misc]


@pytest.mark.parametrize("path", [None, Path("/a"), b"/a", "", "/a\0", "/\ud800"])
def test_invalid_path(client: Client, send: MagicMock, path: object) -> None:
    """Malformed input fails before the transport opens a connection."""
    with pytest.raises(ConfigurationError):
        client.files.stat(path)  # type: ignore[arg-type]
    with pytest.raises(ConfigurationError):
        client.files.read(path)  # type: ignore[arg-type]
    send.assert_not_called()


def test_relative_path(client: Client, send: MagicMock) -> None:
    """The target decides whether a path is absolute."""
    send.return_value = _reply(
        {"error": {"code": "invalid_request", "message": "relative"}}, 400
    )
    with pytest.raises(AgentError) as error:
        client.files.space("a")
    assert error.value.status == 400 and error.value.code == "invalid_request"
    send.assert_called_once()
    assert send.call_args.args == ("GET", "/v1/files/space?path=a")


@pytest.mark.parametrize(
    "change",
    [
        {"path": ""},
        {"path": None},
        {"path": "/\0"},
        {"path": "/\udfff"},
        {"type": "symlink", "size": 0},
        {"type": "unknown", "size": 0},
        {"type": "directory"},
        {"error": "denied"},
        {"error": None},
        {"size": True},
        {"size": 2**63},
        {"mode": None},
        {"mode": "644"},
        {"mode": "0888"},
        {"mode": 644},
        {"modified_at": "2026-12-20T01:02:03+01:00"},
        {"modified_at": None},
    ],
)
def test_invalid_stat(
    client: Client, send: MagicMock, change: dict[str, object]
) -> None:
    send.return_value = _reply({**_STAT, **change})
    with pytest.raises(ProtocolError):
        client.files.stat("/a")


@pytest.mark.parametrize("value", [-1, True, 3.5, None, "1"])
@pytest.mark.parametrize("name", ["total_bytes", "available_bytes"])
def test_invalid_space(
    client: Client, send: MagicMock, name: str, value: object
) -> None:
    send.return_value = _reply({"total_bytes": 1, "available_bytes": 1, name: value})
    with pytest.raises(ProtocolError):
        client.files.space("/a")


@pytest.mark.parametrize(
    "change",
    [
        {"size": -1},
        {"size": 2**63},
        {"size": False},
        {"path": None},
        {"sha256": "A" * 64},
        {"sha256": "a" * 63},
        {"sha256": "g" * 64},
        {"sha256": None},
    ],
)
def test_invalid_checksum(
    client: Client, send: MagicMock, change: dict[str, object]
) -> None:
    send.return_value = _reply({**_SUM, **change})
    with pytest.raises(ProtocolError):
        client.files.checksum("/a")


def test_unexpected_status(client: Client, send: MagicMock) -> None:
    send.return_value = _reply(_SUM, 201)
    with pytest.raises(ProtocolError, match="201"):
        client.files.checksum("/a")
    send.assert_called_once()
