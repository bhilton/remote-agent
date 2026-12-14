"""Exercise failure paths that need a scripted peer or local credentials."""

import datetime as dt
import http.client
import io
import json
from http.client import BadStatusLine, IncompleteRead, RemoteDisconnected
from pathlib import Path
from unittest.mock import MagicMock

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ed25519
from urllib3 import HTTPResponse
from urllib3.exceptions import ProtocolError, ReadTimeoutError, SSLError

import controller


def _response(data: object, status: int = 200) -> HTTPResponse:
    body = data if isinstance(data, bytes) else json.dumps(data).encode()
    return HTTPResponse(body=io.BytesIO(body), status=status, preload_content=False)


def _process(**fields: object) -> HTTPResponse:
    return _response(
        {
            "request_id": "request",
            "id": "process",
            "state": "finished",
            "outcome": "exited",
            "exit_code": 0,
            "stdout": {"data": "AA==", "size": 1, "more": False},
            "stderr": {"data": "/w==", "size": 1, "more": False},
            **fields,
        }
    )


@pytest.fixture
def pool(monkeypatch: pytest.MonkeyPatch) -> MagicMock:
    """Intercept only transport setup, keeping real response parsing and reads."""
    connection = MagicMock()
    connection.__enter__.return_value = connection
    monkeypatch.setattr(controller, "_connect", lambda *args: connection)
    monkeypatch.setattr("controller.uuid.uuid4", lambda: "request")
    return connection


def _run(tmp_path: Path) -> int:
    return controller.main(
        [
            "--agent",
            "https://localhost",
            "--ca",
            "ca",
            "--cert",
            "cert",
            "--key",
            "key",
            "--results",
            str(tmp_path / "results"),
            "--",
            "program",
            "--flag",
            "two words",
        ]
    )


@pytest.mark.parametrize(
    ("chunks", "status", "attempts"),
    [(b"GARBAGE\r\n", 2, 1), (b"5\r\n{", 0, 2), (b"1\r\n{\r\n", 0, 2)],
)
def test_chunked_start(
    pool: MagicMock, tmp_path: Path, chunks: bytes, status: int, attempts: int
) -> None:
    """Only a lost response warrants repeating a start, including between chunks."""
    sock = MagicMock()
    sock.makefile.return_value = io.BytesIO(
        b"HTTP/1.1 201 Created\r\nTransfer-Encoding: chunked\r\n\r\n" + chunks
    )
    raw = http.client.HTTPResponse(sock, method="POST")
    raw.begin()
    response = HTTPResponse(
        body=raw,
        headers=dict(raw.getheaders()),
        status=raw.status,
        original_response=raw,
        preload_content=False,
    )
    pool.urlopen.side_effect = [response, _process()]
    assert _run(tmp_path) == status
    assert pool.urlopen.call_count == attempts


@pytest.mark.parametrize(
    "cause",
    [
        RemoteDisconnected("lost"),
        ConnectionResetError("reset"),
        IncompleteRead(b"{", 10),
    ],
)
def test_lost_start_and_waits(
    pool: MagicMock, tmp_path: Path, cause: Exception
) -> None:
    """Repeat a lost start exactly once and keep waiting through unfinished states."""
    pool.urlopen.side_effect = [
        ProtocolError("Connection aborted.", cause),
        _process(state="accepted"),
        _process(state="running"),
        _process(),
    ]
    assert _run(tmp_path) == 0
    first, repeat, wait, again = pool.urlopen.call_args_list
    assert first == repeat
    query = "?wait=finished&timeout=60&include_output=true"
    assert first.args == ("POST", "/v1/processes" + query)
    assert json.loads(first.kwargs["body"]) == {
        "request_id": "request",
        "argv": ["program", "--flag", "two words"],
        "capture": {"stdout": "file", "stderr": "file"},
    }
    assert wait == again
    assert wait.args == ("GET", "/v1/processes/process" + query)
    for call in pool.urlopen.call_args_list:
        assert call.kwargs["retries"] is False
        assert call.kwargs["redirect"] is False


@pytest.mark.parametrize(
    ("responses", "reason"),
    [
        (
            [
                ReadTimeoutError(MagicMock(), "/", "lost"),
                ProtocolError("Connection aborted.", RemoteDisconnected("lost")),
            ],
            "lost",
        ),
        ([ProtocolError("Connection aborted.", BadStatusLine("not HTTP"))], "not HTTP"),
        ([SSLError("bad certificate")], "TLS"),
        (
            [_response({"error": {"code": "disk_full", "message": "no space"}}, 500)],
            "HTTP 500: disk_full: no space",
        ),
        ([_response(b"not an error", 302)], "HTTP 302"),
        ([_response(b"invalid")], "Expecting value"),
        ([_process(exit_code=False)], "exit code"),
        (
            [
                _process(state="running"),
                ProtocolError("Connection aborted.", RemoteDisconnected("lost")),
            ],
            "lost",
        ),
    ],
)
def test_failure(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    responses: list[object],
    reason: str,
) -> None:
    """Abort without retrying rejection, invalid data or a lost lookup."""
    pool.urlopen.side_effect = responses
    assert _run(tmp_path) == 2
    assert pool.urlopen.call_count == len(responses)
    diagnostics = capsys.readouterr().err
    assert reason in diagnostics
    assert "request_id=request" in diagnostics


def test_interrupt(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """Cancellation closes the pool without sending a stop."""
    pool.urlopen.side_effect = [_process(state="running"), KeyboardInterrupt()]
    assert _run(tmp_path) == 130
    pool.__exit__.assert_called_once()
    assert pool.urlopen.call_count == 2
    assert "id=process" in capsys.readouterr().err


@pytest.mark.parametrize(
    ("outcome", "code"),
    [
        ("exited", 0xFFFFFFFF),
        ("future", 0),
        ("stopped", 0),
    ],
)
def test_remote_failure(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    outcome: str,
    code: int,
) -> None:
    """Preserve future outcomes and full exit codes without treating them as success."""
    pool.urlopen.return_value = _process(outcome=outcome, exit_code=code)
    assert _run(tmp_path) == 1
    assert json.loads(capsys.readouterr().out) == {
        "request_id": "request",
        "id": "process",
        "outcome": outcome,
        "exit_code": code,
    }


@pytest.mark.parametrize(
    ("length", "snapshot", "status"),
    [
        ("x", 4, 2),
        ("-1", 4, 2),
        ("3", 5, 2),
        ("3", 3, 0),
    ],
)
def test_continuation_length(
    pool: MagicMock,
    tmp_path: Path,
    length: str,
    snapshot: int,
    status: int,
) -> None:
    """The stream may grow but a complete download must cover the snapshot."""
    pool.urlopen.side_effect = [
        _process(stdout={"data": "AA==", "size": snapshot, "more": True}),
        HTTPResponse(
            body=io.BytesIO(b"abc"),
            status=200,
            headers={"Content-Length": length},
            preload_content=False,
        ),
    ]
    assert _run(tmp_path) == status
    assert pool.urlopen.call_count == 2
    assert (tmp_path / "results/stdout").read_bytes() == b"\x00abc"


def test_truncated_output(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """Retain delivered chunks and both prefixes after a short body."""
    partial = b"x" * 123
    continuation = HTTPResponse(
        body=io.BytesIO(partial),
        status=200,
        headers={"Content-Length": "65537"},
        preload_content=False,
    )
    pool.urlopen.side_effect = [
        _process(stdout={"data": "AA==", "size": 65538, "more": True}),
        continuation,
    ]
    assert _run(tmp_path) == 2
    assert pool.urlopen.call_args.args == (
        "GET",
        "/v1/processes/process/stdout?offset=1",
    )
    assert continuation.closed
    assert "incomplete output" in capsys.readouterr().err
    assert (tmp_path / "results/stdout").read_bytes() == b"\x00" + partial
    assert (tmp_path / "results/stderr").read_bytes() == b"\xff"


def test_encrypted_key(tmp_path: Path) -> None:
    """Verify the SSL loader rejects encryption without invoking a terminal."""
    key = ed25519.Ed25519PrivateKey.generate()
    name = x509.Name([x509.NameAttribute(x509.NameOID.COMMON_NAME, "test")])
    now = dt.datetime.now(dt.UTC)
    cert = (
        x509.CertificateBuilder()
        .issuer_name(name)
        .subject_name(name)
        .public_key(key.public_key())
        .serial_number(1)
        .not_valid_before(now)
        .not_valid_after(now + dt.timedelta(days=1))
        .add_extension(x509.BasicConstraints(ca=True, path_length=None), critical=True)
        .sign(key, None)
    )
    ca = tmp_path / "cert.pem"
    ca.write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    encrypted = tmp_path / "key.pem"
    encrypted.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.BestAvailableEncryption(b"temporary"),
        )
    )
    with pytest.raises(ValueError, match="unencrypted"):
        controller._tls(ca, ca, encrypted)
