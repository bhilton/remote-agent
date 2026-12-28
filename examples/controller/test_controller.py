"""Exercise failure paths that need a scripted peer or local credentials."""

import base64
import errno
import http.client
import io
import json
from collections.abc import Callable
from http.client import BadStatusLine, IncompleteRead, RemoteDisconnected
from pathlib import Path
from threading import Event, Thread, current_thread
from unittest.mock import MagicMock, patch

import pytest
from urllib3 import HTTPResponse
from urllib3.exceptions import ProtocolError, ReadTimeoutError, SSLError

import controller
import processes
from process_fixture import record
from remote_agent import Client, StartRequest, TransientTransportError


def _response(data: object, status: int = 200) -> HTTPResponse:
    body = data if isinstance(data, bytes) else json.dumps(data).encode()
    return HTTPResponse(body=io.BytesIO(body), status=status, preload_content=False)


_PREFIX = bytes(65536)


def _continued(remaining: int) -> dict[str, object]:
    return {
        "data": base64.b64encode(_PREFIX).decode(),
        "size": len(_PREFIX) + remaining,
        "more": True,
    }


def _process(state: str = "finished", **fields: object) -> HTTPResponse:
    fields.setdefault("stdout", {"data": "AA==", "size": 1, "more": False})
    fields.setdefault("stderr", {"data": "/w==", "size": 1, "more": False})
    return _response(record(state, **fields))


def _metadata(state: str = "finished", **fields: object) -> HTTPResponse:
    """Return the metadata-only response to a wait or recovery probe."""
    fields.setdefault("stdout", {"size": 1})
    fields.setdefault("stderr", {"size": 1})
    return _response(record(state, **fields))


def _client() -> Client:
    return Client(
        "https://localhost", ca=Path("ca"), cert=Path("cert"), key=Path("key")
    )


_REQUEST = StartRequest(
    request_id="request", argv=["program"], expected_instance_id="original"
)


@pytest.fixture
def pool(monkeypatch: pytest.MonkeyPatch) -> MagicMock:
    """Intercept only transport setup, keeping real response parsing and reads."""
    connection = MagicMock()
    monkeypatch.setattr(
        "remote_agent._transport._pool", lambda *args, **kwargs: connection
    )
    monkeypatch.setattr("controller.new_request_id", lambda: "request")
    return connection


_CONNECTION = [
    "--agent",
    "https://localhost",
    "--ca",
    "ca",
    "--cert",
    "cert",
    "--key",
    "key",
]


_TARGET = {"version": "1.2.3", "os": "linux", "arch": "arm64"}


@pytest.mark.parametrize(
    ("flags", "connect", "read"),
    [([], 15, 90), (["--connect-timeout", "2", "--read-timeout", "5"], 2, 5)],
)
def test_inspect(
    capsys: pytest.CaptureFixture[str], flags: list[str], connect: float, read: float
) -> None:
    """Report the full agent description even when new work is blocked."""
    info = {
        **_TARGET,
        "instance_id": "Opaque-ID",
        "process_cleanup_ready": False,
        "future": {"items": [None, 7]},
    }
    with patch("remote_agent._transport._pool") as factory:
        pool = factory.return_value
        pool.urlopen.return_value = _response(info)
        assert controller.main([*_CONNECTION, "--inspect", *flags]) == 0
    factory.assert_called_once_with(
        "https://localhost",
        ca=Path("ca"),
        cert=Path("cert"),
        key=Path("key"),
        connect_timeout=connect,
        read_timeout=read,
    )
    pool.close.assert_called_once_with()
    assert json.loads(capsys.readouterr().out) == info
    pool.urlopen.assert_called_once()
    assert pool.urlopen.call_args.args == ("GET", "/v1/agent")
    assert pool.urlopen.call_args.kwargs["retries"] is False
    assert pool.urlopen.call_args.kwargs["redirect"] is False


@pytest.mark.parametrize(
    ("status", "body"),
    [
        (302, {**_TARGET, "instance_id": "other"}),
        (503, {**_TARGET, "instance_id": "unavailable"}),
        (200, b"{"),
        (200, []),
        (200, _TARGET),
        (200, {**_TARGET, "instance_id": ""}),
        (200, {**_TARGET, "instance_id": 42}),
        (200, {"instance_id": "id-only"}),
        (200, {**_TARGET, "instance_id": "valid", "process_cleanup_ready": 1}),
    ],
)
def test_inspect_failure(
    pool: MagicMock, capsys: pytest.CaptureFixture[str], status: int, body: object
) -> None:
    """An unusable identity or failed request must leave stdout empty."""
    pool.urlopen.return_value = _response(body, status)
    assert controller.main([*_CONNECTION, "--inspect"]) == 2
    captured = capsys.readouterr()
    assert not captured.out
    assert "inspect" in captured.err
    assert pool.urlopen.call_count == 1


@pytest.mark.parametrize(
    "flags",
    [
        ["--results", "results", "--", "program"],
        ["--upload", "local", "remote"],
        ["--download", "remote", "local"],
        ["--resume"],
        ["--live"],
        ["--log", "log"],
        ["--submission-recovery-timeout", "5"],
        ["--recovery-timeout", "0"],
        ["--", "program"],
    ],
)
def test_inspect_options(pool: MagicMock, flags: list[str]) -> None:
    """Reject command and transfer options before contacting the agent."""
    with pytest.raises(SystemExit) as exc:
        controller.main([*_CONNECTION, "--inspect", *flags])
    assert exc.value.code == 2
    pool.urlopen.assert_not_called()


@pytest.mark.parametrize(
    "flags",
    [
        ["--results", "run", "--", "program"],
        ["--results", "run", "--expected-instance-id", "", "--", "program"],
        ["--inspect", "--expected-instance-id", "instance"],
        ["--upload", "local", "remote", "--expected-instance-id", "instance"],
        ["--download", "remote", "local", "--expected-instance-id", ""],
    ],
)
def test_instance_options(
    pool: MagicMock, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, flags: list[str]
) -> None:
    """Only commands require and accept a nonempty instance ID."""
    monkeypatch.chdir(tmp_path)
    with pytest.raises(SystemExit) as exc:
        controller.main([*_CONNECTION, *flags])
    assert exc.value.code == 2
    pool.urlopen.assert_not_called()
    assert not (tmp_path / "run").exists()


def _run(tmp_path: Path, *flags: str) -> int:
    return controller.main(
        [
            *_CONNECTION,
            "--results",
            str(tmp_path / "results"),
            "--expected-instance-id=Opaque-ID",
            *flags,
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
        _metadata(state="running"),
        _metadata(state="running"),
        _metadata(),
        _process(),
    ]
    status = _run(tmp_path)
    calls = pool.urlopen.call_args_list
    assert [call.args for call in calls[2:5]] == [
        ("GET", "/v1/processes/process?wait=finished&timeout=60")
    ] * 3
    assert status == 0
    first, repeat, *_, final = calls
    assert first.kwargs == repeat.kwargs
    assert repeat.args == ("POST", "/v1/processes?include_output=true")
    query = "?wait=finished&timeout=60&include_output=true"
    assert first.args == ("POST", "/v1/processes" + query)
    assert json.loads(first.kwargs["body"]) == {
        "request_id": "request",
        "expected_instance_id": "Opaque-ID",
        "argv": ["program", "--flag", "two words"],
        "capture": {"stdout": "file", "stderr": "file"},
    }
    assert final.args == ("GET", "/v1/processes/process?include_output=true")
    for call in pool.urlopen.call_args_list:
        assert call.kwargs["retries"] is False
        assert call.kwargs["redirect"] is False


@pytest.mark.parametrize(
    ("responses", "reason"),
    [
        (
            [
                ReadTimeoutError(MagicMock(), "/", "lost"),
                _response(b"", 404),
            ],
            "HTTP 404",
        ),
        (
            [
                ReadTimeoutError(MagicMock(), "/", "lost"),
                _response(
                    {
                        "error": {
                            "code": "request_index_incomplete",
                            "message": "repair",
                        }
                    },
                    503,
                ),
            ],
            "HTTP 503: request_index_incomplete: repair",
        ),
        (
            [
                ReadTimeoutError(MagicMock(), "/", "lost"),
                _response(
                    {
                        "error": {
                            "code": "containment_unavailable",
                            "message": "repair",
                        }
                    },
                    503,
                ),
            ],
            "HTTP 503: containment_unavailable: repair",
        ),
        (
            [
                ReadTimeoutError(MagicMock(), "/", "lost"),
                _response(
                    {
                        "error": {
                            "code": "cleanup_unconfirmed",
                            "message": "repair",
                        }
                    },
                    503,
                ),
            ],
            "HTTP 503: cleanup_unconfirmed: repair",
        ),
        (
            [ProtocolError("Connection aborted.", BadStatusLine("not HTTP"))],
            "not HTTP",
        ),
        ([SSLError("bad certificate")], "TLS"),
        (
            [_response({"error": {"code": "disk_full", "message": "no space"}}, 500)],
            "HTTP 500: disk_full: no space",
        ),
        ([_response(b"not an error", 302)], "HTTP 302"),
        ([_response(b"invalid")], "invalid JSON response"),
        ([_process(exit_code=False)], "invalid exit_code"),
        (
            [
                _process(state="running"),
                ProtocolError("Response ended prematurely"),
                _response(b"", 404),
            ],
            "HTTP 404",
        ),
        (
            [
                _process(state="running"),
                ProtocolError("Connection aborted.", RemoteDisconnected("lost")),
                _process(id="different"),
            ],
            "different process ID",
        ),
        (
            [_process(state="running"), _metadata(request_id="other")],
            "inconsistent process identity",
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
    """Abort without retrying rejection, invalid data or a changed identity."""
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
    pool.close.assert_called_once_with()
    assert pool.urlopen.call_count == 2
    out, err = capsys.readouterr()
    assert not out
    assert "id=process" in err and "expected_instance_id=Opaque-ID" in err
    assert "submission outcome unknown" not in err.lower()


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
        "stdout_complete": True,
        "stderr_complete": True,
    }


@pytest.mark.parametrize(
    ("length", "remaining", "status", "retained"),
    [
        ("x", 3, 2, b""),
        ("-1", 3, 2, b""),
        ("3", 4, 2, b"abc"),
        ("3", 2, 0, b"abc"),
    ],
)
def test_continuation_length(
    pool: MagicMock,
    tmp_path: Path,
    length: str,
    remaining: int,
    status: int,
    retained: bytes,
) -> None:
    """Reject bad framing but preserve valid partial evidence of a short snapshot."""
    pool.urlopen.side_effect = [
        _process(stdout=_continued(remaining)),
        _raw(b"abc", length),
    ]
    assert _run(tmp_path) == status
    assert pool.urlopen.call_count == 2
    assert (tmp_path / "results/stdout").read_bytes() == _PREFIX + retained
    assert (tmp_path / "results/stderr").read_bytes() == b"\xff"


def test_truncated_output(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """Retain delivered chunks and both prefixes after a short body."""
    partial = b"x" * 123
    continuation = _raw(partial, 65537)
    pool.urlopen.side_effect = [
        _process(stdout=_continued(65537)),
        continuation,
        _response(b"", 416),
    ]
    assert _run(tmp_path) == 2
    assert pool.urlopen.call_args.args == (
        "GET",
        "/v1/processes/process/stdout?offset=65659",
    )
    assert continuation.closed
    assert "incomplete output" in capsys.readouterr().err
    assert (tmp_path / "results/stdout").read_bytes() == _PREFIX + partial
    assert (tmp_path / "results/stderr").read_bytes() == b"\xff"


@pytest.mark.parametrize("action", [["--inspect"], ["--upload", "local", "remote"]])
def test_missing_ca(
    action: list[str], tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """Report client setup failures before inspection or file transfer."""
    connection = _CONNECTION.copy()
    connection[connection.index("--ca") + 1] = str(tmp_path / "missing.pem")
    assert controller.main([*connection, *action]) == 2
    captured = capsys.readouterr()
    assert not captured.out
    assert action[0][2:] in captured.err
    assert "CA bundle" in captured.err


@pytest.mark.parametrize("live", [True, False])
def test_submission_backoff(
    pool: MagicMock, live: bool, capsys: pytest.CaptureFixture[str]
) -> None:
    """Keep replaying one body without waiting through repeated refusals."""
    reply = _metadata() if live else _process()
    pool.urlopen.side_effect = [ConnectionRefusedError("down")] * 3 + [reply]
    with _client() as client, patch.object(Event, "wait", return_value=False):
        processes.start(client, _REQUEST, live=live)
    first, *retries = pool.urlopen.call_args_list
    assert len(retries) == 3
    for retry in retries:
        assert retry.kwargs == first.kwargs
        assert retry.args == (
            "POST",
            "/v1/processes" + ("" if live else "?include_output=true"),
        )
    diagnostics = capsys.readouterr().err
    assert diagnostics.count("submission backoff") == 1
    assert "down" in diagnostics and "request_id=request" in diagnostics


@pytest.mark.parametrize("success", [True, False])
def test_submission_deadline(
    pool: MagicMock,
    tmp_path: Path,
    success: bool,
    capsys: pytest.CaptureFixture[str],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """An outstanding POST can resolve identity after the last retry start."""
    clock = 0
    monkeypatch.setattr("processes.monotonic", lambda: clock)

    def send(*args: object, **kwargs: object) -> HTTPResponse:
        nonlocal clock
        if pool.urlopen.call_count == 1:
            raise ConnectionRefusedError("lost")
        clock = 2
        if not success:
            raise ConnectionRefusedError("still down")
        return _process()

    pool.urlopen.side_effect = send
    assert _run(tmp_path, "--submission-recovery-timeout", "2") == (0 if success else 2)
    assert pool.urlopen.call_count == 2
    out, err = capsys.readouterr()
    if success:
        assert json.loads(out)["id"] == "process"
        assert "submission recovered" in err.lower()
        assert "submission outcome unknown" not in err.lower()
    else:
        _assert_unresolved(out, err)
        assert (
            "may have started" in err
            and "still down" in err
            and "request_id=request" in err
        )


def test_cancel_backoff(pool: MagicMock) -> None:
    """Cancellation interrupts a delayed live retry."""
    stopped = Event()
    pool.urlopen.side_effect = ConnectionRefusedError("down")

    def cancel(delay: float) -> bool:
        if delay > 0:
            stopped.set()
        return stopped.is_set()

    with (
        patch.object(stopped, "wait", side_effect=cancel),
        _client() as client,
        pytest.raises(TransientTransportError),
    ):
        processes.start(
            client,
            _REQUEST,
            live=True,
            cancelled=stopped,
        )
    assert pool.urlopen.call_count == 2


def test_cancelled_submission(pool: MagicMock) -> None:
    """A late failure of a cancelled submission cannot trigger another POST."""
    stopped = Event()

    def lose(*args: object, **kwargs: object) -> None:
        stopped.set()
        raise ProtocolError("Response ended prematurely")

    pool.urlopen.side_effect = lose
    with _client() as client, pytest.raises(TransientTransportError):
        processes.start(client, _REQUEST, live=True, cancelled=stopped)
    assert pool.urlopen.call_count == 1


@pytest.mark.parametrize("reason", ["runner_lost", "reboot"])
def test_interrupted_probe(
    pool: MagicMock, tmp_path: Path, reason: str, capsys: pytest.CaptureFixture[str]
) -> None:
    """A finished probe establishes the outcome before a separate prefix lookup."""
    pool.urlopen.side_effect = [
        _process(state="running"),
        ProtocolError("Response ended prematurely"),
        _metadata(outcome="interrupted", interrupt_reason=reason),
        _process(outcome="interrupted", interrupt_reason=reason),
    ]
    assert _run(tmp_path) == 1
    assert pool.urlopen.call_args_list[-2].args == ("GET", "/v1/processes/process")
    assert pool.urlopen.call_args.args == (
        "GET",
        "/v1/processes/process?include_output=true",
    )
    assert json.loads(capsys.readouterr().out)["interrupt_reason"] == reason


def _raw(data: bytes, length: int | str) -> HTTPResponse:
    return HTTPResponse(
        body=io.BytesIO(data),
        status=200,
        headers={
            "Content-Length": str(length),
            "Content-Type": "application/octet-stream",
        },
        preload_content=False,
    )


def test_resume_partial(pool: MagicMock, tmp_path: Path) -> None:
    """A short body advances the next offset by exactly the bytes kept."""
    pool.urlopen.side_effect = [
        _process(stdout=_continued(4)),
        _raw(b"a", 4),
        _raw(b"bc", 3),
        _raw(b"d", 1),
    ]
    assert _run(tmp_path) == 0
    assert (tmp_path / "results/stdout").read_bytes() == _PREFIX + b"abcd"
    assert [call.args for call in pool.urlopen.call_args_list[1:]] == [
        ("GET", f"/v1/processes/process/stdout?offset={offset}")
        for offset in (65536, 65537, 65539)
    ]


@pytest.mark.parametrize("failure", ["prefix", "status", "late"])
def test_output_isolation(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    failure: str,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """A failed stdout must leave stderr eligible for its own continuation."""
    stream = _continued(1)
    replies: list[object] = [
        _process(stdout=None if failure == "prefix" else stream, stderr=stream)
    ]
    if failure == "status":
        replies.append(_response(b"", 404))
    elif failure == "late":
        monkeypatch.setattr(
            "recovery.monotonic", lambda: 2 if pool.urlopen.call_count >= 3 else 0
        )
        replies.extend([ProtocolError("Response ended prematurely"), _raw(b"x", 1)])
    replies.append(_raw(b"y", 1))
    pool.urlopen.side_effect = replies
    assert _run(tmp_path, "--recovery-timeout", "2") == 2
    summary = json.loads(capsys.readouterr().out)
    assert summary["exit_code"] == 0 and not summary["stdout_complete"]
    assert summary["stderr_complete"]
    assert (tmp_path / "results/stderr").read_bytes() == _PREFIX + b"y"
    if failure == "late":
        assert (tmp_path / "results/stdout").read_bytes() == _PREFIX


@pytest.mark.parametrize("error", [TimeoutError(), OSError(errno.ENOSPC, "full")])
def test_local_failure(
    pool: MagicMock,
    tmp_path: Path,
    error: OSError,
    capsys: pytest.CaptureFixture[str],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """Never retry a local timeout. Stop all streams on a full disk."""
    stream = _continued(1)
    original = Path.open

    def open_file(path: Path, mode: str = "r", **kwargs: object) -> object:
        if path.name == "stdout" and mode == "ab":
            file = MagicMock()
            file.__enter__.return_value.write.side_effect = error
            return file
        return original(path, mode)

    monkeypatch.setattr(Path, "open", open_file)
    pool.urlopen.side_effect = [
        _process(stdout=stream, stderr=stream),
        _raw(b"x", 1),
        _raw(b"y", 1),
    ]
    assert _run(tmp_path) == 2
    summary = json.loads(capsys.readouterr().out)
    assert summary["exit_code"] == 0 and not summary["stdout_complete"]
    assert summary["stderr_complete"] is isinstance(error, TimeoutError)
    assert pool.urlopen.call_count == (3 if isinstance(error, TimeoutError) else 2)


def test_resume_wait(pool: MagicMock, tmp_path: Path) -> None:
    """A running probe restores the normal long wait without another POST."""
    pool.urlopen.side_effect = [
        _process(state="accepted"),
        ProtocolError("Response ended prematurely"),
        _metadata(state="running"),
        _metadata(),
        _process(),
    ]
    assert _run(tmp_path) == 0
    _, wait, probe, resumed, final = pool.urlopen.call_args_list
    assert probe.args == ("GET", "/v1/processes/process")
    assert final.args == ("GET", "/v1/processes/process?include_output=true")
    assert resumed == wait
    assert "wait=finished" in resumed.args[1]


def test_wait_expiry(
    pool: MagicMock,
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Do not save prefixes from a probe that outlived the outage limit."""
    monkeypatch.setattr(
        "recovery.monotonic", lambda: 2 if pool.urlopen.call_count >= 3 else 0
    )
    pool.urlopen.side_effect = [
        _process(state="running"),
        ProtocolError("Response ended prematurely"),
        _process(),
    ]
    assert _run(tmp_path, "--recovery-timeout", "2") == 2
    assert "recovery timeout" in capsys.readouterr().err
    assert not (tmp_path / "results/stdout").exists()


def test_malformed_length_disconnect(pool: MagicMock, tmp_path: Path) -> None:
    """Broken framing remains permanent when reading the body also fails."""
    response = _raw(b"", 1)
    response.headers["Content-Length"] = "bad"
    with patch.object(
        response, "read1", side_effect=ProtocolError("Response ended prematurely")
    ):
        pool.urlopen.side_effect = [
            _process(stdout=_continued(1)),
            response,
        ]
        assert _run(tmp_path) == 2
    assert pool.urlopen.call_count == 2


@pytest.mark.parametrize(
    ("header", "value", "status"),
    [
        ("Content-Type", "text/plain", 2),
        ("Content-Encoding", "gzip", 2),
        ("Content-Type", "Application/Octet-Stream; version=1", 0),
        ("Content-Encoding", "identity", 0),
    ],
)
def test_output_representation(
    pool: MagicMock, tmp_path: Path, header: str, value: str, status: int
) -> None:
    """Only a raw representation shares the captured file's byte offsets."""
    response = _raw(b"B", 1)
    response.headers[header] = value
    pool.urlopen.side_effect = [
        _process(stdout=_continued(1)),
        response,
    ]
    assert _run(tmp_path) == status
    assert (tmp_path / "results/stdout").read_bytes() == (
        _PREFIX if status else _PREFIX + b"B"
    )


def test_short_declaration_disconnect(pool: MagicMock, tmp_path: Path) -> None:
    """A broken body cannot make an already short declaration recoverable."""
    pool.urlopen.side_effect = [
        _process(stdout=_continued(3)),
        _raw(b"B", 2),
        _raw(b"CD", 2),
    ]
    assert _run(tmp_path) == 2
    assert pool.urlopen.call_count == 2
    assert (tmp_path / "results/stdout").read_bytes() == _PREFIX + b"B"


def test_growth_before_disconnect(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """A resumed response must cover growth seen before the disconnect."""
    stream = _continued(1)
    pool.urlopen.side_effect = [
        _process(stdout=stream, stderr=stream),
        _raw(b"BC", 5),
        _raw(b"", 0),
        _raw(b"Z", 1),
    ]
    assert _run(tmp_path) == 2
    summary = json.loads(capsys.readouterr().out)
    assert not summary["stdout_complete"] and summary["stderr_complete"]
    assert (tmp_path / "results/stdout").read_bytes() == _PREFIX + b"BC"
    assert (tmp_path / "results/stderr").read_bytes() == _PREFIX + b"Z"


def test_interrupt_collection(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """Cancellation preserves the known result and already collected stderr."""
    pool.urlopen.side_effect = [
        _process(stdout=_continued(1)),
        KeyboardInterrupt(),
    ]
    assert _run(tmp_path) == 130
    summary = json.loads(capsys.readouterr().out)
    assert summary["exit_code"] == 0
    assert not summary["stdout_complete"] and summary["stderr_complete"]


def _internal() -> HTTPResponse:
    return _response({"error": {"code": "internal", "message": "read failed"}}, 500)


@pytest.mark.parametrize("expiry_request", [4, 5])
def test_final_lookup_deadline(
    expiry_request: int,
    pool: MagicMock,
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """An expired outage cannot start verification or separate downloads."""
    monkeypatch.setattr(
        "recovery.monotonic",
        lambda: 2 if pool.urlopen.call_count >= expiry_request else 0,
    )
    replies: list[object] = [
        _process(state="running"),
        _metadata(),
        ProtocolError("Response ended prematurely"),
        _internal(),
    ]
    if expiry_request == 5:
        replies.append(_metadata())
    pool.urlopen.side_effect = replies
    assert _run(tmp_path, "--recovery-timeout", "2") == 2
    assert pool.urlopen.call_count == expiry_request
    output = capsys.readouterr()
    assert "recovery timeout" in output.err
    result = json.loads(output.out)
    assert result["outcome"] == "exited" and result["exit_code"] == 0
    assert not result["stdout_complete"] and not result["stderr_complete"]


def test_final_prefix_retry(pool: MagicMock, tmp_path: Path) -> None:
    """Retry only the prefix lookup, then continue from the full decoded prefix."""
    pool.urlopen.side_effect = [
        _process(state="running"),
        _process(stdout={"size": 65536}, stderr={"size": 0}),
        ProtocolError("Response ended prematurely"),
        _process(
            stdout=_continued(1),
            stderr={"data": "", "size": 0, "more": False},
        ),
        _raw(b"x", 1),
    ]
    assert _run(tmp_path) == 0
    _, _, first, retry, raw = pool.urlopen.call_args_list
    assert first == retry
    assert raw.args == ("GET", "/v1/processes/process/stdout?offset=65536")
    assert (tmp_path / "results/stdout").read_bytes() == bytes(65536) + b"x"
    assert (tmp_path / "results/stderr").read_bytes() == b""


@pytest.mark.parametrize("waited", [False, True])
def test_cleanup(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str], waited: bool
) -> None:
    """Cleanup can resolve between completion and retrieval without changing success."""
    replies = []
    if waited:
        replies.extend([_process(state="running"), _metadata(cleanup="unconfirmed")])
    cleanup = "confirmed" if waited else "unconfirmed"
    pool.urlopen.side_effect = [*replies, _process(cleanup=cleanup)]
    assert _run(tmp_path) == 0
    assert json.loads(capsys.readouterr().out)["cleanup"] == cleanup


@pytest.mark.parametrize("verify", [False, True])
@pytest.mark.parametrize(
    "failure",
    [
        lambda: _process(id="other", cleanup="confirmed"),
        lambda: _process(request_id="other"),
        lambda: _process(state="running"),
        lambda: _process(outcome="interrupted"),
        lambda: _process(exit_code=1),
        lambda: _process(exit_code=False),
        lambda: _response({"error": {"code": "internal", "message": None}}, 500),
        lambda: _response({"error": {"code": "disk_full", "message": "internal"}}, 500),
        lambda: _response({"error": {"code": "internal", "message": "missing"}}, 404),
        lambda: KeyboardInterrupt(),
    ],
)
def test_final_lookup_failure(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    failure: Callable[[], HTTPResponse | KeyboardInterrupt],
    verify: bool,
) -> None:
    """Neither lookup can replace the known outcome or supply unverified bytes."""
    replies = [_process(state="accepted"), _metadata(cleanup="unconfirmed")]
    if verify:
        replies.append(_internal())
    reply = failure()
    pool.urlopen.side_effect = [*replies, reply]
    assert _run(tmp_path) == (130 if isinstance(reply, KeyboardInterrupt) else 2)
    assert pool.urlopen.call_count == len(replies) + 1
    summary = json.loads(capsys.readouterr().out)
    assert summary["exit_code"] == 0 and summary["outcome"] == "exited"
    assert summary["cleanup"] == "unconfirmed"
    assert not summary["stdout_complete"] and not summary["stderr_complete"]
    assert not list((tmp_path / "results").iterdir())


def test_verified_fallback(pool: MagicMock, tmp_path: Path) -> None:
    """Retry the bare check, then read even the stream reported empty."""
    pool.urlopen.side_effect = [
        _process(state="running"),
        _process(stdout={"size": 0}, stderr={"size": 1}),
        _internal(),
        ProtocolError("Response ended prematurely"),
        _process(stdout={"size": 0}, stderr={"size": 1}),
        _raw(b"", 0),
        _raw(b"E", 1),
    ]
    assert _run(tmp_path) == 0
    path = "/v1/processes/process"
    assert [call.args for call in pool.urlopen.call_args_list[3:]] == [
        ("GET", path),
        ("GET", path),
        ("GET", path + "/stdout?offset=0"),
        ("GET", path + "/stderr?offset=0"),
    ]


@pytest.mark.parametrize(("before", "after"), [(2, 1), (1, 2)])
def test_fallback_size(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    before: int,
    after: int,
) -> None:
    """Both sizes bind the raw read. Preserve short evidence and collect stderr."""
    pool.urlopen.side_effect = [
        _process(state="running"),
        _metadata(stdout={"size": before}),
        _internal(),
        _metadata(stdout={"size": after}),
        _raw(b"A", 1),
        _raw(b"B", 1),
    ]
    assert _run(tmp_path) == 2
    summary = json.loads(capsys.readouterr().out)
    assert not summary["stdout_complete"] and summary["stderr_complete"]
    assert (tmp_path / "results/stdout").read_bytes() == b"A"
    assert (tmp_path / "results/stderr").read_bytes() == b"B"


@pytest.mark.parametrize("size", [False, -1, 2])
def test_invalid_wait_size(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str], size: int
) -> None:
    """An invalid or unsatisfied wait size affects only the corresponding stream."""
    pool.urlopen.side_effect = [
        _process(state="running"),
        _process(stdout={"size": size}, stderr={"size": 1}),
        _process(),
    ]
    assert _run(tmp_path) == 2
    assert pool.urlopen.call_count == 3
    summary = json.loads(capsys.readouterr().out)
    assert not summary["stdout_complete"] and summary["stderr_complete"]
    assert (tmp_path / "results/stderr").read_bytes() == b"\xff"


@pytest.mark.parametrize("live", [False, True])
@pytest.mark.parametrize("lost", [False, True])
def test_instance_refusal(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    live: bool,
    lost: bool,
) -> None:
    """A refusal says nothing about an attempt whose response was lost."""
    refusal = _response(
        {"error": {"code": "agent_instance_changed", "message": "changed"}}, 409
    )
    pool.urlopen.side_effect = (
        [ConnectionResetError("lost"), refusal] if lost else [refusal]
    )
    assert _run(tmp_path, *(["--live"] if live else [])) == 2
    calls = pool.urlopen.call_args_list
    assert len(calls) == (2 if lost else 1)
    for call in calls:
        assert call.args[0] == "POST"
        assert call.kwargs["body"] == calls[0].kwargs["body"]
        assert json.loads(call.kwargs["body"])["expected_instance_id"] == "Opaque-ID"
    out, err = capsys.readouterr()
    assert "HTTP 409: agent_instance_changed: changed" in err
    if lost:
        _assert_unresolved(out, err)
    else:
        assert not out
        assert "request_id=request" in err and "expected_instance_id=Opaque-ID" in err
        assert "submission recovered" not in err.lower()
        assert "submission refused" in err.lower()
        assert "submission outcome unknown" not in err.lower()


@pytest.mark.parametrize("live", [False, True])
@pytest.mark.parametrize(
    "invalid",
    [
        {"request_id": "other"},
        {"id": ""},
        {"id": "."},
        {"id": ".."},
        {"state": "unknown"},
    ],
)
def test_invalid_submission_recovery(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    live: bool,
    invalid: dict[str, str],
) -> None:
    """Receiving a success status alone cannot establish a process identity."""
    reply = _metadata if live else _process
    pool.urlopen.side_effect = [ConnectionResetError("lost"), reply(**invalid)]
    assert _run(tmp_path, *(["--live"] if live else [])) == 2
    assert pool.urlopen.call_count == 2
    _assert_unresolved(*capsys.readouterr())


def _assert_unresolved(out: str, err: str) -> None:
    assert not out
    assert "request_id=request" in err and "expected_instance_id=Opaque-ID" in err
    assert "submission outcome unknown" in err.lower() and "reconcile" in err.lower()
    assert "submission recovered" not in err.lower()
    assert "submission refused" not in err.lower()


def _error(status: int, code: object) -> HTTPResponse:
    return _response({"error": {"code": code, "message": "failure"}}, status)


@pytest.mark.parametrize("live", [False, True])
@pytest.mark.parametrize(
    ("failure", "reason", "lost"),
    [
        (lambda: _error(409, "future_refusal"), "HTTP 409", False),
        (lambda: _error(500, "internal"), "HTTP 500", False),
        (lambda: _error(404, "process_not_found"), "HTTP 404", False),
        (lambda: _error(409, ["agent_instance_changed"]), "HTTP 409", False),
        (lambda: _error(409, "request_index_incomplete"), "HTTP 409", False),
        (lambda: _error(503, "request_index_incomplete"), "HTTP 503", True),
        (lambda: _response(b"{", 409), "HTTP 409", False),
        (lambda: _process(id=""), "missing or invalid id", False),
        (
            lambda: ProtocolError(
                "Connection aborted.", BadStatusLine("not HTTP" + "x" * 1024 + "tail")
            ),
            "not HTTP",
            False,
        ),
        (lambda: SSLError("bad certificate"), "bad certificate", False),
        (lambda: SSLError("bad certificate"), "bad certificate", True),
        (KeyboardInterrupt, "cancel", False),
    ],
)
def test_submission_failure(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    live: bool,
    failure: Callable[[], HTTPResponse | BaseException],
    reason: str,
    lost: bool,
) -> None:
    """Only a valid refusal for the first POST can rule out execution."""
    reply = failure()
    pool.urlopen.side_effect = (
        [ConnectionResetError("lost"), reply] if lost else [reply]
    )
    assert _run(tmp_path, *(["--live"] if live else [])) == (
        130 if isinstance(reply, KeyboardInterrupt) else 2
    )
    calls = pool.urlopen.call_args_list
    assert len(calls) == (2 if lost else 1)
    for call in calls:
        assert call.args[0] == "POST"
        assert call.kwargs["body"] == calls[0].kwargs["body"]
    out, err = capsys.readouterr()
    assert reason.lower() in err.lower()
    if isinstance(reply, SSLError):
        assert "TLS failure" in err
    if isinstance(reply, ProtocolError):
        assert "tail" not in err
    _assert_unresolved(out, err)


def test_submission_interrupt_coordinator(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Ctrl+C reaches the coordinator while the worker still awaits a response."""
    pending = Event()
    release = Event()
    workers: list[Thread] = []

    def submit(*args: object, **kwargs: object) -> None:
        assert not workers
        workers.append(current_thread())
        pending.set()
        assert release.wait(5)
        raise ConnectionResetError("late loss")

    def interrupt(*, timeout: float) -> None:
        assert pending.wait(5)
        raise KeyboardInterrupt

    pool.urlopen.side_effect = submit
    try:
        with patch("live.Queue.get", side_effect=interrupt):
            assert _run(tmp_path, "--live") == 130
    finally:
        release.set()
        for worker in workers:
            worker.join(5)
            assert not worker.is_alive()
    pool.urlopen.assert_called_once()
    assert pool.urlopen.call_args.args == ("POST", "/v1/processes")
    _assert_unresolved(*capsys.readouterr())


def test_submission_interrupt_before_delivery(
    pool: MagicMock,
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """A queued reply cannot resolve submission until the coordinator accepts it."""
    pool.urlopen.side_effect = [ConnectionResetError("lost"), _process()]
    with patch("live._Collection._receive", side_effect=KeyboardInterrupt):
        assert _run(tmp_path, "--live") == 130
    assert [call.args[0] for call in pool.urlopen.call_args_list] == ["POST", "POST"]
    _assert_unresolved(*capsys.readouterr())


@pytest.mark.parametrize("flags", [[], ["--live"], ["--log", "/log"]])
def test_invalid_command(
    pool: MagicMock,
    tmp_path: Path,
    flags: list[str],
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Reject an invalid request before submission or the first log worker."""
    assert (
        controller.main(
            [
                *_CONNECTION,
                "--results",
                str(tmp_path / "results"),
                "--expected-instance-id=instance",
                *flags,
                "--",
                "invalid\x00argument",
            ]
        )
        == 2
    )
    pool.urlopen.assert_not_called()
    out, err = capsys.readouterr()
    assert not out and "invalid argv" in err
    assert "submission outcome unknown" not in err.lower()


def test_opaque_process_id(pool: MagicMock, tmp_path: Path) -> None:
    """The client quotes the original identifier once for every typed GET."""
    pid = "a/b%?"
    pool.urlopen.side_effect = [
        _process(state="running", id=pid),
        _metadata(id=pid),
        _process(id=pid, stdout=_continued(1)),
        _raw(b"x", 1),
    ]
    assert _run(tmp_path) == 0
    assert [call.args[1] for call in pool.urlopen.call_args_list[1:]] == [
        "/v1/processes/a%2Fb%25%3F?wait=finished&timeout=60",
        "/v1/processes/a%2Fb%25%3F?include_output=true",
        "/v1/processes/a%2Fb%25%3F/stdout?offset=65536",
    ]


def test_invalid_final_prefix(
    pool: MagicMock, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """A valid size does not make a truncated inline prefix usable."""
    pool.urlopen.side_effect = [
        _process(state="running"),
        _metadata(),
        _process(stdout={"data": "AA==", "size": 65537, "more": True}),
    ]
    assert _run(tmp_path) == 2
    assert pool.urlopen.call_count == 3
    summary = json.loads(capsys.readouterr().out)
    assert summary["outcome"] == "exited"
    assert not summary["stdout_complete"] and summary["stderr_complete"]
    assert not (tmp_path / "results/stdout").exists()
    assert (tmp_path / "results/stderr").read_bytes() == b"\xff"
