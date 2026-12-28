"""Script directory operations at the HTTPS boundary."""

import json
from dataclasses import FrozenInstanceError
from io import BytesIO
from unittest.mock import MagicMock

import pytest
from urllib3 import HTTPResponse

import remote_agent
from remote_agent import (
    AgentConnectionError,
    AgentError,
    Client,
    ConfigurationError,
    ProtocolError,
)

_TIME = "2026-12-20T01:02:03.123456789Z"
_DIR = {"path": "/a", "type": "directory", "size": 0, "modified_at": _TIME}


def _reply(data: object, status: int = 200) -> HTTPResponse:
    return HTTPResponse(
        body=BytesIO(json.dumps(data).encode()), status=status, preload_content=False
    )


@pytest.mark.parametrize(
    ("exclusive", "status"), [(False, 200), (False, 201), (True, 201)]
)
def test_mkdir(client: Client, send: MagicMock, exclusive: bool, status: int) -> None:
    send.return_value = _reply({**_DIR, "mode": "0750", "new": 1}, status)
    result = client.files.mkdir("/./a", exclusive=exclusive)
    send.assert_called_once()
    assert send.call_args.args == ("POST", "/v1/files/mkdir?path=%2F.%2Fa")
    assert send.call_args.kwargs["headers"] == {"Content-Type": "application/json"}
    assert send.call_args.kwargs["body"] == (
        b'{"exclusive":true}' if exclusive else b"{}"
    )
    assert result == remote_agent.DirectoryResult(
        created=status == 201,
        info=remote_agent.FileInfo(
            path="/a", type="directory", size=0, modified_at=_TIME, mode="0750"
        ),
    )
    with pytest.raises(FrozenInstanceError):
        result.created = False  # type: ignore[misc]


def test_exclusive_conflict(client: Client, send: MagicMock) -> None:
    send.return_value = _reply(
        {"error": {"code": "already_exists", "message": "exists"}}, 409
    )
    with pytest.raises(AgentError) as error:
        client.files.mkdir("/a", exclusive=True)
    assert error.value.status == 409 and error.value.code == "already_exists"
    send.assert_called_once()


@pytest.mark.parametrize(
    ("status", "change"),
    [
        (200, {}),
        (202, {}),
        (201, {"type": "file"}),
        (201, {"type": "symlink"}),
        (201, {"error": "denied"}),
        (201, {"size": 1}),
    ],
)
def test_invalid_creation(
    client: Client, send: MagicMock, status: int, change: dict[str, object]
) -> None:
    send.return_value = _reply({**_DIR, **change}, status)
    with pytest.raises(ProtocolError):
        client.files.mkdir("/a", exclusive=True)


def test_listing(client: Client, send: MagicMock) -> None:
    send.return_value = _reply(
        {
            "entries": [
                {**_DIR, "error": "denied"},
                {**_DIR, "path": "/0", "type": "symlink", "future": 0},
            ],
            "complete": True,
        }
    )
    listing = client.files.list("/雪 +&", recursive=True)
    send.assert_called_once()
    assert send.call_args.args == (
        "GET",
        "/v1/files/list?path=%2F%E9%9B%AA%20%2B%26&recursive=true",
    )
    assert listing == remote_agent.FileListing(
        entries=(
            remote_agent.FileInfo(
                path="/a", type="directory", size=0, modified_at=_TIME, error="denied"
            ),
            remote_agent.FileInfo(path="/0", type="symlink", size=0, modified_at=_TIME),
        )
    )
    assert not listing.complete
    with pytest.raises(FrozenInstanceError):
        listing.entries = ()  # type: ignore[misc]


@pytest.mark.parametrize(
    "entry",
    [
        None,
        {},
        {**_DIR, "error": ""},
        {**_DIR, "error": None},
        {**_DIR, "error": "oops", "type": "file"},
        {**_DIR, "type": "symlink", "size": 1},
        {**_DIR, "mode": "8888"},
    ],
)
def test_invalid_later_entry(client: Client, send: MagicMock, entry: object) -> None:
    send.return_value = _reply({"entries": [_DIR, entry]})
    with pytest.raises(ProtocolError):
        client.files.list("/", recursive=True)


@pytest.mark.parametrize(
    "data", [{}, {"entries": {}}, {"entries": [{**_DIR, "error": "oops"}]}]
)
def test_invalid_listing(client: Client, send: MagicMock, data: object) -> None:
    send.return_value = _reply(data)
    with pytest.raises(ProtocolError):
        client.files.list("/")


def test_truncated_listing(client: Client, send: MagicMock) -> None:
    body = json.dumps({"entries": [_DIR]}).encode()
    send.return_value = HTTPResponse(
        body=BytesIO(body[:-2]), status=200, preload_content=False
    )
    with pytest.raises(ProtocolError):
        client.files.list("/")


def test_listing_limit(client: Client, send: MagicMock) -> None:
    body = b'{"entries":[]}'.ljust(16 << 20)
    send.side_effect = [
        HTTPResponse(body=BytesIO(data), status=200, preload_content=False)
        for data in (body, body + b" ")
    ]
    assert client.files.list("/").complete
    assert send.call_args.args == ("GET", "/v1/files/list?path=%2F")
    with pytest.raises(ProtocolError, match="exceeds"):
        client.files.list("/")


@pytest.mark.parametrize("recursive", [False, True])
def test_remove(client: Client, send: MagicMock, recursive: bool) -> None:
    send.return_value = HTTPResponse(body=BytesIO(), status=204, preload_content=False)
    client.files.remove(r"C:\a%2F", recursive=recursive, missing_ok=True)
    send.assert_called_once()
    suffix = "&recursive=true" if recursive else ""
    assert send.call_args.args == ("DELETE", "/v1/files?path=C%3A%5Ca%252F" + suffix)
    assert send.call_args.kwargs["body"] is None


@pytest.mark.parametrize(
    ("status", "code"),
    [
        (404, "file_not_found"),
        (404, "other"),
        (403, "file_not_found"),
        (409, "directory_not_empty"),
    ],
)
def test_missing_ok(client: Client, send: MagicMock, status: int, code: str) -> None:
    data = {"error": {"code": code, "message": "failed"}}
    send.side_effect = [_reply(data, status), _reply(data, status)]
    with pytest.raises(AgentError):
        client.files.remove("/a")
    if (status, code) == (404, "file_not_found"):
        client.files.remove("/a", missing_ok=True)
    else:
        with pytest.raises(AgentError):
            client.files.remove("/a", missing_ok=True)
    assert send.call_count == 2


@pytest.mark.parametrize("status", [200, 204, 404])
def test_invalid_removal(client: Client, send: MagicMock, status: int) -> None:
    # A live HTTP parser may hide illegal body bytes on a 204. This case
    # checks the bytes the connection pool actually exposes to the client.
    send.return_value = _reply({}, status)
    with pytest.raises(ProtocolError):
        client.files.remove("/a", missing_ok=True)


@pytest.mark.parametrize(
    ("method", "option"),
    [
        ("mkdir", "exclusive"),
        ("list", "recursive"),
        ("remove", "recursive"),
        ("remove", "missing_ok"),
    ],
)
def test_options(client: Client, send: MagicMock, method: str, option: str) -> None:
    call = getattr(client.files, method)
    for invalid in (0, 1, "false", None):
        with pytest.raises(ConfigurationError):
            call("/a", **{option: invalid})
    with pytest.raises(TypeError):
        call("/a", True)
    with pytest.raises(ConfigurationError):
        call("")
    send.assert_not_called()


@pytest.mark.parametrize(
    ("method", "options"),
    [
        ("mkdir", {"exclusive": True}),
        ("list", {"recursive": True}),
        ("remove", {"recursive": True, "missing_ok": True}),
    ],
)
def test_lost_reply(
    client: Client, send: MagicMock, method: str, options: dict[str, bool]
) -> None:
    send.side_effect = ConnectionResetError()
    with pytest.raises(AgentConnectionError):
        getattr(client.files, method)("/a", **options)
    send.assert_called_once()
    assert send.call_args.kwargs["retries"] is False
    assert send.call_args.kwargs["redirect"] is False
