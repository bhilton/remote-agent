"""Script independent live HTTP exchanges, including interrupted bodies."""

import errno
import io
import json
import ssl
from collections.abc import Generator
from pathlib import Path
from threading import Event
from time import monotonic
from unittest.mock import MagicMock
from urllib.parse import parse_qs, urlsplit

import pytest
from urllib3 import HTTPResponse
from urllib3.exceptions import ProtocolError, ReadTimeoutError, SSLError

import controller
import frames
import live


def _frame(event: str, **fields: object) -> bytes:
    return json.dumps({"event": event, **fields}).encode() + b"\n"


def _data(offset: int, data: bytes, **fields: object) -> bytes:
    return _frame("data", offset=offset, len=len(data), **fields) + data


def _stream(
    data: bytes = b"",
    media: str = "output",
    status: int = 200,
    *,
    chunked: bool = False,
) -> HTTPResponse:
    framing = (
        {"Transfer-Encoding": "chunked"}
        if chunked
        else {"Content-Length": str(len(data))}
    )
    return HTTPResponse(
        body=io.BytesIO(data),
        status=status,
        headers={"Content-Type": f"application/vnd.remote-agent.{media}", **framing},
        preload_content=False,
    )


def _record(state: str = "finished", pid: str = "p", **fields: object) -> HTTPResponse:
    return _stream(
        json.dumps(
            {
                "id": pid,
                "request_id": "r",
                "state": state,
                "outcome": "exited",
                "exit_code": 7,
                **fields,
            }
        ).encode(),
        "json",
    )


class _Peer:
    def __init__(self, root: Path):
        self.root = root
        self.posts = 0
        self.start = _record()
        self.replies: dict[str, list[object]] = {
            "stderr": [_stream()],
            "stdout": [_stream()],
        }
        self.paths: dict[str, list[str]] = {}

    def request(self, method: str, url: str, **opts: object) -> object:
        assert opts["redirect"] is opts["retries"] is opts["preload_content"] is False
        if method == "POST":
            self.posts += 1
            assert url == "/v1/processes"
            return self.start
        key = urlsplit(url).path.split("/")[-1]
        self.paths.setdefault(key, []).append(url)
        reply = self.replies[key].pop(0)
        if isinstance(reply, BaseException):
            raise reply
        if callable(reply):
            return reply()
        return reply

    def run(self, *flags: str) -> int:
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
                str(self.root),
                "--expected-instance-id=Live-ID",
                "--live",
                *flags,
                "--",
                "program",
            ]
        )


@pytest.fixture
def peer(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> _Peer:
    """Control responses by endpoint so scheduling order does not affect assertions."""
    peer = _Peer(tmp_path / "results")
    pool = MagicMock()
    pool.__enter__.return_value = pool
    pool.urlopen.side_effect = peer.request
    monkeypatch.setattr(controller, "_connect", lambda *args: pool)
    monkeypatch.setattr("controller.uuid.uuid4", lambda: "r")
    return peer


@pytest.mark.parametrize(
    ("name", "value"),
    [
        ("heartbeat-seconds", "0"),
        ("heartbeat-seconds", "301"),
        ("stream-timeout", "5"),
        ("read-timeout", "60"),
        ("connect-timeout", "nan"),
        ("recovery-timeout", "-1"),
        ("submission-recovery-timeout", "0"),
        ("submission-recovery-timeout", "inf"),
        ("log-drain-timeout", "0"),
        ("read-timeout", "inf"),
    ],
)
def test_invalid_timing(peer: _Peer, name: str, value: str) -> None:
    """Reject invalid timing before reserving storage or submitting work."""
    with pytest.raises(SystemExit) as exc:
        peer.run("--" + name, value)
    assert exc.value.code == 2
    assert not peer.root.exists()
    assert not peer.posts


@pytest.mark.parametrize(
    "response", [_stream(), _stream(media="follow", status=302), SSLError("alert")]
)
def test_preflight(
    peer: _Peer, response: object, capsys: pytest.CaptureFixture[str]
) -> None:
    """A rejected follow prevents submission, even on a redirect."""
    peer.replies["follow"] = [response]
    assert peer.run("--log", "/x") == 2
    assert not peer.posts
    assert len(peer.paths["follow"]) == 1
    out, err = capsys.readouterr()
    assert not out and "submission outcome unknown" not in err.lower()


@pytest.mark.parametrize(
    "bad",
    [
        b"null\n",
        b"{",
        b"{}\n",
        _frame("heartbeat", offset=0),
        _frame("data", len=1, offset=False) + b"x",
        _frame("data", offset=0, len=0),
        _frame("data", offset=0, len=65537),
        _data(1, b"x"),
        _data(0, b"aa")[:-1],
        _frame("data", offset=0, len=True) + b"x",
        b"x" * (4 * 1024 * 1024 + 1),
    ],
)
def test_invalid_output(bad: bytes) -> None:
    """Clean HTTP completion never excuses a partial or invalid frame."""
    with pytest.raises(ValueError):
        list(frames.output([bad], 0))


def test_fragmented() -> None:
    """Unknown payloads do not advance the offset, even across chunk boundaries."""
    body = (
        _frame("future", len=2)
        + b"\n\xff"
        + _frame("heartbeat", extra=1)
        + _data(0, b"\x00\xff\n")
    )
    assert list(frames.output((bytes([n]) for n in body), 0)) == [b"", b"\x00\xff\n"]


@pytest.mark.parametrize(
    "response",
    [_stream(media="follow"), _stream(status=416), _stream(b"{"), SSLError("alert")],
)
def test_isolation(
    peer: _Peer, response: object, capsys: pytest.CaptureFixture[str]
) -> None:
    """A failed output cannot suppress the other output or known remote outcome."""
    peer.replies["stdout"] = [response]
    peer.replies["stderr"] = [_stream(_data(0, b"ok"))]
    assert peer.run() == 2
    assert (peer.root / "stderr").read_bytes() == b"ok"
    assert len(peer.paths["stdout"]) == 1
    assert json.loads(capsys.readouterr().out) == {
        "id": "p",
        "request_id": "r",
        "outcome": "exited",
        "exit_code": 7,
        "stdout_complete": False,
        "stderr_complete": True,
    }


def test_live_cleanup(peer: _Peer, capsys: pytest.CaptureFixture[str]) -> None:
    """A release leaves the command's nonzero exit status intact."""
    peer.start = _record(cleanup="released")
    assert peer.run() == 1
    summary = json.loads(capsys.readouterr().out)
    assert summary["cleanup"] == "released" and summary["exit_code"] == 7


def _broken(data: bytes, error: BaseException, media: str = "output") -> HTTPResponse:
    response = _stream(media=media, chunked=True)

    def chunks(*args: object, **kwargs: object) -> Generator[bytes]:
        yield data
        raise error

    response.stream = chunks  # type: ignore[method-assign]
    return response


def test_resume_output_and_wait(
    peer: _Peer, capsys: pytest.CaptureFixture[str]
) -> None:
    """Probe after a failed wait and resume only after complete output frames."""
    peer.start = _record("running")
    lost = ProtocolError("Response ended prematurely")
    peer.replies["p"] = [lost, _record("running"), _record()]
    peer.replies["stdout"] = [
        _broken(_data(0, b"ab") + _data(2, b"cd")[:-1], lost),
        _broken(_frame("heartbeat"), ReadTimeoutError(MagicMock(), "/", "timeout")),
        _stream(_data(2, b"cd")),
    ]
    assert peer.run("--recovery-timeout", "0.4") == 1
    assert peer.paths["p"] == [
        "/v1/processes/p?wait=finished&timeout=60",
        "/v1/processes/p",
        "/v1/processes/p?wait=finished&timeout=60",
    ]
    assert [parse_qs(urlsplit(p).query)["offset"] for p in peer.paths["stdout"]] == [
        ["0"],
        ["2"],
        ["2"],
    ]
    assert (peer.root / "stdout").read_bytes() == b"abcd"
    err = capsys.readouterr().err
    assert err.count("connection lost") == err.count("connection recovered") == 3


def test_backoff(monkeypatch: pytest.MonkeyPatch) -> None:
    """An outage has one deadline and a capped jittered delay."""
    job = live._Job("logs")
    job.lost(100, 2)
    assert job.retry == 2
    for ceiling in (1, 2, 4, 8, 16, 30, 30):
        jitter = MagicMock(return_value=ceiling)
        monkeypatch.setattr("recovery.random.uniform", jitter)
        job.lost(100, 3)
        jitter.assert_called_once_with(ceiling / 2, ceiling)
        assert job.retry == 3 + ceiling
        assert job.deadline == 102


_CURSOR = _frame("cursor", cursor="c+")
_FOUND = _frame("found", file=1, path="/x", offset=0)


def _quiet(started: Event, stop: Event) -> HTTPResponse:
    response = _stream(media="follow", chunked=True)

    def chunks(*args: object, **kwargs: object) -> Generator[bytes]:
        started.set()
        stop.wait(3)
        yield _FOUND + _data(0, b"late", file=1) + _CURSOR

    response.stream = chunks  # type: ignore[method-assign]
    response.shutdown = stop.set  # type: ignore[method-assign]
    return response


def test_logs(peer: _Peer, capsys: pytest.CaptureFixture[str]) -> None:
    """Discard uncommitted data and create new segments on every resume."""
    started, stop = Event(), Event()
    peer.start = _record("running")

    def finish() -> HTTPResponse:
        assert started.wait(3)
        return _record()

    peer.replies["p"] = [finish]
    peer.replies["follow"] = [
        ConnectionRefusedError(),
        _broken(
            _FOUND
            + _data(0, b"abc", file=1)
            + _CURSOR
            + _CURSOR
            + _data(3, b"bad", file=1),
            ConnectionResetError(),
            "follow",
        ),
        _quiet(started, stop),
        _stream(
            _frame("found", file=1, path="/x", offset=3)
            + _frame("renamed", file=1, path="/x.1")
            + _data(3, b"def", file=1)
            + _frame("rotated", file=1, offset=6)
            + _frame("found", file=2, path="/x", offset=0)
            + _CURSOR,
            "follow",
        ),
    ]
    assert peer.run("--log", "/x*", "--log", "/y", "--recovery-timeout", "0.45") == 1
    assert stop.is_set()
    paths = [parse_qs(urlsplit(path).query) for path in peer.paths["follow"]]
    assert paths[0] == paths[1] == {"path": ["/x*", "/y"], "heartbeat_seconds": ["5"]}
    assert paths[2] == paths[1] | {"cursor": ["c+"]}
    assert paths[3] == {"path": ["/x*", "/y"], "once": ["true"], "cursor": ["c+"]}
    logs = peer.root / "logs"
    assert (logs / "000001").read_bytes() == b"abc"
    assert (logs / "000002").read_bytes() == b"def"
    assert not (logs / "000003").exists()
    events = [
        json.loads(line) for line in (logs / "events.jsonl").read_text().splitlines()
    ]
    assert [e["event"] for e in events] == [
        "found",
        "segment",
        "found",
        "renamed",
        "segment",
        "rotated",
        "found",
    ]
    assert events[4] == {
        "event": "segment",
        "response": 3,
        "file": 1,
        "name": "000002",
        "path": "/x.1",
        "offset": 3,
    }
    assert json.loads(capsys.readouterr().out)["logs_complete"]


@pytest.mark.parametrize(
    "loss",
    [
        _frame("lost", path="/z", offset=1),
        _frame("error", message="missing"),
        _frame("truncated", file=1),
    ],
)
def test_loss(peer: _Peer, loss: bytes, capsys: pytest.CaptureFixture[str]) -> None:
    """Possible loss is sticky and still allows later evidence to arrive."""
    trunc = b"truncated" in loss
    body = (
        _FOUND
        + _data(0, b"a", file=1)
        + loss
        + _data(0 if trunc else 1, b"b", file=1)
        + _CURSOR
    )
    peer.replies["follow"] = [_quiet(Event(), Event()), _stream(body, "follow")]
    assert peer.run("--log", "/x") == 2
    assert not json.loads(capsys.readouterr().out)["logs_complete"]
    logs = peer.root / "logs"
    assert (logs / "000001").read_bytes() == (b"a" if trunc else b"ab")
    if trunc:
        assert (logs / "000002").read_bytes() == b"b"


@pytest.mark.parametrize(
    ("data", "once"),
    [
        (_CURSOR, False),
        (b"", True),
        (_CURSOR + _FOUND, True),
        (_frame("cursor", cursor=""), True),
    ],
)
def test_incomplete_follow(data: bytes, once: bool) -> None:
    """Only one-shot collection can end normally with a final cursor."""
    with pytest.raises(ValueError):
        list(frames.batches([data], once))


def test_recovery_deadline(peer: _Peer) -> None:
    """A blocked request before headers cannot outlive the recovery budget."""
    release = Event()

    def blocked() -> HTTPResponse:
        release.wait(3)
        return _stream(_data(0, b"late"))

    peer.replies["stdout"] = [ConnectionResetError(), blocked]
    try:
        started = monotonic()
        assert peer.run("--recovery-timeout", "0.1") == 2
        assert monotonic() - started < 2
        assert len(peer.paths["stdout"]) == 2
    finally:
        release.set()
    assert (peer.root / "stdout").read_bytes() == b""


@pytest.mark.parametrize("busy", [True, False])
def test_drain_deadline(
    peer: _Peer, busy: bool, capsys: pytest.CaptureFixture[str]
) -> None:
    """Traffic and stalled reads must both respect the final deadline."""
    stop = Event()
    final = _quiet(Event(), stop)
    if busy:

        def chunks(*args: object, **kwargs: object) -> Generator[bytes]:
            deadline = monotonic() + 3
            while not stop.is_set() and monotonic() < deadline:
                yield _CURSOR

        final.stream = chunks  # type: ignore[method-assign]
    peer.replies["follow"] = [_quiet(Event(), Event()), final]
    assert peer.run("--log", "/x", "--log-drain-timeout", "0.1") == 2
    assert stop.is_set()
    result = capsys.readouterr()
    assert "drain deadline" in result.err
    assert not json.loads(result.out)["logs_complete"]


@pytest.mark.parametrize(
    "failure", [KeyboardInterrupt(), _record(pid="other"), _record("unknown")]
)
def test_stop_monitoring(peer: _Peer, failure: object) -> None:
    """Cancellation or invalid process lookup ends all streams locally."""
    stop = Event()
    peer.start = _record("running")
    peer.replies["follow"] = [_quiet(Event(), stop)]
    peer.replies["p"] = [ConnectionResetError(), failure]
    assert peer.run("--log", "/x") == (
        130 if isinstance(failure, KeyboardInterrupt) else 2
    )
    assert stop.is_set()
    assert peer.posts == 1
    assert len(peer.paths["p"]) == 2


@pytest.mark.parametrize(
    "bad",
    [
        _frame("found", file=0, path="/x", offset=0),
        _frame("found", file=1, path="/x"),
        _frame("error", file=1, message="unknown file"),
        _frame("error"),
        _frame("lost", path="/x"),
        _FOUND + _frame("truncated"),
        _FOUND + _data(1, b"x", file=1),
    ],
)
def test_bad_log_event(
    peer: _Peer, bad: bytes, capsys: pytest.CaptureFixture[str]
) -> None:
    """Malformed log metadata marks only the logs incomplete."""
    peer.replies["follow"] = [
        _quiet(Event(), Event()),
        _stream(bad + _CURSOR, "follow"),
    ]
    assert peer.run("--log", "/x") == 2
    summary = json.loads(capsys.readouterr().out)
    assert not summary["logs_complete"]
    assert summary["stdout_complete"] and summary["stderr_complete"]


@pytest.mark.parametrize("full", [True, False])
def test_storage(
    peer: _Peer,
    full: bool,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Disk exhaustion ends collection while a single file failure stays local."""

    original = Path.touch

    def touch(path: Path, *, exist_ok: bool) -> None:
        if path.name == "stdout":
            raise OSError(errno.ENOSPC if full else errno.EACCES, "cannot create")
        original(path, exist_ok=exist_ok)

    monkeypatch.setattr(Path, "touch", touch)
    assert peer.run() == 2
    summary = json.loads(capsys.readouterr().out)
    assert summary["exit_code"] == 7
    assert not summary["stdout_complete"]
    assert summary["stderr_complete"] is not full
    assert ("stderr" in peer.paths) is not full


def test_bad_length(peer: _Peer) -> None:
    """urllib3 can otherwise silently fall back to reading until disconnect."""
    response = _stream()
    response.headers["Content-Length"] = "-1"
    peer.replies["stdout"] = [response]
    assert peer.run() == 2
    assert len(peer.paths["stdout"]) == 1


def test_cancelled_submission() -> None:
    """A late failure of a cancelled submission cannot trigger another POST."""
    import processes

    pool = MagicMock()
    stopped = Event()

    def lose(*args: object, **kwargs: object) -> None:
        stopped.set()
        raise ProtocolError("Response ended prematurely")

    pool.urlopen.side_effect = lose
    with pytest.raises(ProtocolError):
        processes.start(
            pool,
            "r",
            ["program"],
            expected_instance_id="original",
            live=True,
            cancelled=stopped,
        )
    assert pool.urlopen.call_count == 1


def test_unknown_log_payload() -> None:
    """Consume unknown payloads without retaining them or hiding a missing cursor."""
    unknown = _frame("future", len=3) + b"\xff\n\x00"
    batches = list(
        frames.batches([unknown[:-1], unknown[-1:] + _FOUND + _CURSOR], True)
    )
    assert batches == [frames.Batch([(json.loads(_FOUND), b"")], "c+")]
    with pytest.raises(ValueError, match="unexpected end"):
        list(frames.batches([_CURSOR + unknown], True))


@pytest.mark.parametrize("error", [ssl.SSLEOFError(), SSLError(ssl.SSLEOFError())])
def test_tls_eof(peer: _Peer, error: Exception) -> None:
    """An unexpected TLS disconnect is recoverable on a live read."""
    peer.replies["stdout"] = [error, _stream(_data(0, b"ok"))]
    assert peer.run() == 1
    assert (peer.root / "stdout").read_bytes() == b"ok"


@pytest.mark.parametrize(
    "error", [ssl.SSLError("alert"), ssl.SSLCertVerificationError()]
)
def test_tls_rejection(peer: _Peer, error: Exception) -> None:
    """TLS rejection stays permanent even through the urllib3 wrapper."""
    peer.replies["stdout"] = [SSLError(error)]
    assert peer.run() == 2
    assert len(peer.paths["stdout"]) == 1


@pytest.mark.parametrize(
    "headers",
    [
        [],
        [("Transfer-Encoding", "gzip")],
        [("Transfer-Encoding", "chunked"), ("Transfer-Encoding", "chunked")],
        [("Transfer-Encoding", "chunked"), ("Content-Length", "0")],
        [("Content-Length", "0"), ("Content-Length", "0")],
        [("Content-Length", "0"), ("Content-Type", "text/plain")],
    ],
)
def test_ambiguous_stream(peer: _Peer, headers: list[tuple[str, str]]) -> None:
    """Refuse ambiguous framing or media type before consuming any evidence."""
    response = _stream(_data(0, b"bad"))
    del response.headers["Content-Length"]
    response.headers["Content-Type"] += "; charset=binary"
    for key, value in headers:
        response.headers.add(key, value)
    peer.replies["stdout"] = [response]
    assert peer.run() == 2
    assert not (peer.root / "stdout").read_bytes()
    assert len(peer.paths["stdout"]) == 1


@pytest.mark.parametrize("prefix", [b"", _CURSOR])
def test_nonzero_discovery(peer: _Peer, prefix: bytes) -> None:
    """A cursor from this response cannot account for a missing log prefix."""
    body = (
        prefix
        + _frame("found", file=1, path="/x", offset=3)
        + _data(3, b"bad", file=1)
        + _CURSOR
    )
    peer.replies["follow"] = [_quiet(Event(), Event()), _stream(body, "follow")]
    assert peer.run("--log", "/x") == 2
    assert not (peer.root / "logs/000001").exists()


def test_late_submission(
    peer: _Peer, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """An outstanding live start can resolve identity after its retry deadline."""
    clock = 0
    monkeypatch.setattr("processes.monotonic", lambda: clock)

    def send(method: str, url: str, **opts: object) -> object:
        nonlocal clock
        reply = peer.request(method, url, **opts)
        if method == "POST":
            body = opts["body"]
            assert isinstance(body, bytes)
            assert json.loads(body)["expected_instance_id"] == "Live-ID"
            if peer.posts == 1:
                raise ConnectionRefusedError("down")
            clock = 2
        return reply

    connection = MagicMock()
    connection.__enter__.return_value.urlopen.side_effect = send
    monkeypatch.setattr(controller, "_connect", lambda *args: connection)
    assert peer.run("--submission-recovery-timeout", "2") == 1
    assert peer.posts == 2
    out, err = capsys.readouterr()
    assert json.loads(out)["id"] == "p"
    assert "submission recovered" in err.lower()
    assert "submission outcome unknown" not in err.lower()


@pytest.mark.parametrize("finished", [False, True])
def test_interrupt_collection(
    peer: _Peer, finished: bool, capsys: pytest.CaptureFixture[str]
) -> None:
    """Only report the outcome when it was known before cancellation."""
    if not finished:
        peer.start = _record("running")
        peer.replies["p"] = [KeyboardInterrupt()]
    peer.replies["stdout"] = [KeyboardInterrupt()]
    assert peer.run() == 130
    output, err = capsys.readouterr()
    assert "id=p" in err and "expected_instance_id=Live-ID" in err
    assert "submission outcome unknown" not in err.lower()
    if finished:
        summary = json.loads(output)
        assert summary["exit_code"] == 7
        assert not summary["stdout_complete"]
        assert isinstance(summary["stderr_complete"], bool)
    else:
        assert not output
