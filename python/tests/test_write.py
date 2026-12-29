"""Verify one file upload through the client's HTTPS transport."""

import hashlib
import json
from dataclasses import FrozenInstanceError
from http.client import IncompleteRead
from io import BytesIO
from pathlib import Path
from typing import Any
from unittest.mock import MagicMock

import pytest
from urllib3 import HTTPResponse, exceptions

import remote_agent
from remote_agent import (
    AgentConnectionError,
    AgentError,
    Client,
    ConfigurationError,
    ProtocolError,
)

_TIME = "2026-12-20T01:02:03Z"


def _reply(payload: bytes, status: int = 200, **changes: object) -> HTTPResponse:
    data = dict(
        path="/a",
        type="file",
        size=len(payload),
        modified_at=_TIME,
        sha256=hashlib.sha256(payload).hexdigest(),
    )
    data.update(changes)
    return HTTPResponse(
        body=BytesIO(json.dumps(data).encode()),
        status=status,
        headers={"Content-Type": "application/json; charset=utf-8"},
        preload_content=False,
    )


def _consume(*args: object, **kwargs: Any) -> HTTPResponse:
    chunks = list(kwargs["body"])
    assert all(0 < len(chunk) <= 65536 for chunk in chunks)
    return _reply(b"".join(chunks))


def test_write_bytes(client: Client, send: MagicMock) -> None:
    """A replacement uses bounded chunks and sends explicit zero permissions."""
    payload = bytes(range(256)) * 513
    send.side_effect = _consume
    result = client.files.write("/ +&雪", payload, create_parents=True, mode=0)
    send.assert_called_once()
    assert send.call_args.args == (
        "PUT",
        "/v1/files/content?path=%2F%20%2B%26%E9%9B%AA&create_parents=true&mode=0000",
    )
    options = send.call_args.kwargs
    assert options["headers"] == {
        "Content-Length": str(len(payload)),
        "Content-Type": "application/octet-stream",
    }
    assert options["retries"] is False and options["redirect"] is False
    assert options["preload_content"] is False
    assert result == remote_agent.WriteResult(
        info=remote_agent.FileInfo(
            path="/a", type="file", size=len(payload), modified_at=_TIME
        ),
        created=False,
        sha256=hashlib.sha256(payload).hexdigest(),
    )
    with pytest.raises(FrozenInstanceError):
        result.created = True  # type: ignore[misc]


def test_short_reads(client: Client, send: MagicMock) -> None:
    """Read only the requested bytes, even if the source returns less each time."""
    source = MagicMock()
    source.read.side_effect = [b"a", b"x" * 65536, b"yz"]
    send.side_effect = _consume
    result = client.files.write("/a", source, size=65539, mode=0o777)
    assert result.sha256 == hashlib.sha256(b"a" + b"x" * 65536 + b"yz").hexdigest()
    assert [call.args for call in source.read.call_args_list] == [
        (65536,),
        (65536,),
        (2,),
    ]
    source.seek.assert_not_called()
    source.close.assert_not_called()
    assert send.call_args.args[1].endswith("&mode=0777")


def test_empty(client: Client, send: MagicMock) -> None:
    """An empty stream still creates a file without probing the reader."""
    source = MagicMock()
    response = _reply(b"", 201)
    send.return_value = response
    assert client.files.write("/a", source, size=0).created
    assert send.call_args.args == ("PUT", "/v1/files/content?path=%2Fa")
    assert send.call_args.kwargs["headers"]["Content-Length"] == "0"
    assert list(send.call_args.kwargs["body"]) == []
    source.read.assert_not_called()
    assert response.closed


@pytest.mark.parametrize(
    "options",
    [
        {"source": Path("/a"), "size": 0},
        {"source": BytesIO()},
        {"source": b"", "size": 0},
        {"source": b"", "create_parents": 1},
        *[{"source": b"", "mode": mode} for mode in (False, -1, 0o1000, "777")],
        *[{"source": BytesIO(), "size": size} for size in (True, -1, 2**63, 1.0)],
    ],
)
def test_options(client: Client, send: MagicMock, options: dict[str, Any]) -> None:
    """Reject invalid source and options before sending a request."""
    with pytest.raises(ConfigurationError):
        client.files.write("/a", **options)
    send.assert_not_called()


@pytest.mark.parametrize(
    "bad",
    [
        b"",
        None,
        "x",
        bytearray(b"x"),
        b"xx",
        OSError(),
        TimeoutError(),
        ValueError(),
        EOFError(),
        IncompleteRead(b"x"),
        exceptions.ProtocolError(),
    ],
)
def test_source_error(client: Client, send: MagicMock, bad: object) -> None:
    """A failed second read is a local failure even for a timeout."""
    source = MagicMock()
    source.read.side_effect = [b"x", bad]
    send.side_effect = _consume
    with pytest.raises(remote_agent.UploadSourceError) as error:
        client.files.write("/a", source, size=2)
    assert not isinstance(error.value, remote_agent.TransportError)
    source.close.assert_not_called()
    send.assert_called_once()


def test_cancel(client: Client, send: MagicMock) -> None:
    """Allow the caller to interrupt the upload."""
    source = MagicMock()
    source.read.side_effect = KeyboardInterrupt()
    send.side_effect = _consume
    with pytest.raises(KeyboardInterrupt):
        client.files.write("/a", source, size=2**63 - 1)
    assert send.call_args.kwargs["headers"]["Content-Length"] == str(2**63 - 1)


@pytest.mark.parametrize(
    "change",
    [
        {"type": "directory"},
        {"modified_at": "today"},
        {"mode": "700"},
        {"path": ""},
        {"size": False},
        {"size": 1},
        {"sha256": "0" * 64},
        {"sha256": None},
        {"status": 202},
        {"status": 307},
    ],
)
def test_inconsistent_success(
    client: Client, send: MagicMock, change: dict[str, Any]
) -> None:
    """Check the write response and close it even on a protocol violation."""
    response = _reply(b"", **change)
    send.return_value = response
    with pytest.raises(ProtocolError):
        client.files.write("/a", b"")
    assert response.closed
    send.assert_called_once()


def test_early_success(client: Client, send: MagicMock) -> None:
    """A matching digest for the consumed prefix cannot verify the full upload."""
    response = _reply(b"a", size=2)

    def early(*args: object, **kwargs: Any) -> HTTPResponse:
        assert next(kwargs["body"]) == b"a"
        return response

    source = MagicMock()
    source.read.return_value = b"a"
    send.side_effect = early
    with pytest.raises(ProtocolError):
        client.files.write("/a", source, size=2)
    assert response.closed


def test_rejection(client: Client, send: MagicMock) -> None:
    """Keep the agent's refusal even if the source was never read."""
    response = _reply(b"", 409, error={"code": "not_a_file", "message": "directory"})
    send.return_value = response
    with pytest.raises(AgentError) as error:
        client.files.write("/a", b"data")
    assert error.value.code == "not_a_file"
    assert response.closed
    send.assert_called_once()


def test_disconnect(client: Client, send: MagicMock) -> None:
    """The file may have been published before the connection failed."""

    def disconnect(*args: object, **kwargs: Any) -> None:
        assert b"".join(kwargs["body"]) == b"data"
        raise ConnectionResetError

    send.side_effect = disconnect
    with pytest.raises(AgentConnectionError):
        client.files.write("/a", b"data")
    send.assert_called_once()


@pytest.mark.parametrize("status", [200, 201])
def test_wrong_media(client: Client, send: MagicMock, status: int) -> None:
    """A matching digest in a non-JSON representation cannot confirm a write."""
    response = _reply(b"", status)
    response.headers["Content-Type"] = "text/plain"
    send.return_value = response
    with pytest.raises(ProtocolError):
        client.files.write("/a", b"")
    assert response.closed
