"""Script independent live HTTP exchanges, including interrupted bodies."""

import argparse
import errno
import io
import json
import ssl
from collections.abc import Generator, Iterable
from pathlib import Path
from threading import TIMEOUT_MAX, Event
from time import monotonic
from unittest.mock import MagicMock, patch
from urllib.parse import parse_qs, urlsplit

import pytest
from urllib3 import HTTPResponse
from urllib3.exceptions import ProtocolError, ReadTimeoutError, SSLError

import controller
import live
from process_fixture import record
from remote_agent import AgentConnectionError, LogBatch, LogData, LogFound, OutputData
from remote_agent.logs import Logs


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
    if state == "finished":
        fields.setdefault("exit_code", 7)
    fields.setdefault("request_id", "r")
    return _stream(json.dumps(record(state, id=pid, **fields)).encode(), "json")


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
        self.timeouts: dict[str, object] = {}

    def request(self, method: str, url: str, **opts: object) -> object:
        assert opts["redirect"] is opts["retries"] is opts["preload_content"] is False
        if method == "POST":
            self.posts += 1
            assert url == "/v1/processes"
            return self.start
        key = urlsplit(url).path.split("/")[-1]
        self.paths.setdefault(key, []).append(url)
        if key in ("stdout", "stderr"):
            self.timeouts[key] = getattr(opts["timeout"], "read_timeout", None)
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
    pool.urlopen.side_effect = peer.request
    monkeypatch.setattr("remote_agent._transport._pool", lambda *args, **kwargs: pool)
    monkeypatch.setattr("controller.new_request_id", lambda: "r")
    return peer


@pytest.mark.parametrize(
    ("name", "value"),
    [
        ("heartbeat-seconds", "0"),
        ("heartbeat-seconds", "301"),
        ("stream-timeout", "5"),
        ("stream-timeout", str(TIMEOUT_MAX + 1)),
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

    response.read_chunked = chunks  # type: ignore[method-assign]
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


def _stream_mock(batches: Iterable[LogBatch], stop: Event) -> MagicMock:
    stream = MagicMock()
    stream.__enter__.return_value = stream
    stream.__iter__.return_value = batches
    stream.cancel.side_effect = stop.set
    return stream


@pytest.fixture
def quiet(monkeypatch: pytest.MonkeyPatch) -> Event:
    """Keep live collection open until cancellation on every platform."""
    stop = Event()

    def batches() -> Generator[LogBatch]:
        assert stop.wait(3)
        yield LogBatch((), "late")

    monkeypatch.setattr(
        Logs, "follow", MagicMock(return_value=_stream_mock(batches(), stop))
    )
    return stop


def test_logs(peer: _Peer, capsys: pytest.CaptureFixture[str]) -> None:
    """Discard uncommitted data and create new segments on every resume."""
    started, release, closed = Event(), Event(), Event()

    read = MagicMock(return_value=_CURSOR)

    def blocked_open() -> HTTPResponse:
        # A reconnect may still be waiting for headers when the process finishes.
        response = _stream(_CURSOR, "follow")
        response.close = closed.set  # type: ignore[method-assign]
        response.read1 = read  # type: ignore[method-assign]
        started.set()
        assert release.wait(3)
        return response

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
        _broken(_CURSOR, ConnectionResetError(), "follow"),
        blocked_open,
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
    try:
        assert (
            peer.run("--log", "/x*", "--log", "/y", "--recovery-timeout", "0.45") == 1
        )
    finally:
        release.set()
    assert closed.wait(3)
    read.assert_not_called()
    paths = [parse_qs(urlsplit(path).query) for path in peer.paths["follow"]]
    assert paths[0] == paths[1] == {"path": ["/x*", "/y"], "heartbeat_seconds": ["5"]}
    assert paths[2] == paths[3] == paths[1] | {"cursor": ["c+"]}
    assert paths[4] == {"path": ["/x*", "/y"], "once": ["true"], "cursor": ["c+"]}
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
        _frame("error", file=1, path="/x.old", message="busy"),
        _frame("truncated", file=1),
    ],
)
def test_loss(
    peer: _Peer, quiet: Event, loss: bytes, capsys: pytest.CaptureFixture[str]
) -> None:
    """Possible loss is sticky and still allows later evidence to arrive."""
    trunc = b"truncated" in loss
    body = (
        _FOUND
        + _data(0, b"a", file=1)
        + _frame("renamed", file=1, path="/x.old")
        + loss
        + _CURSOR
        + _data(0 if trunc else 1, b"b", file=1)
        + _CURSOR
    )
    peer.replies["follow"] = [_stream(body, "follow")]
    assert peer.run("--log", "/x") == 2
    assert not json.loads(capsys.readouterr().out)["logs_complete"]
    logs = peer.root / "logs"
    assert (logs / "000001").read_bytes() == (b"a" if trunc else b"ab")
    if trunc:
        assert (logs / "000002").read_bytes() == b"b"
    journal = (logs / "events.jsonl").read_text().splitlines()
    assert json.loads(journal[3]) == {"response": 2, **json.loads(loss)}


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
    peer: _Peer,
    quiet: Event,
    busy: bool,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Traffic and stalled reads must both respect the final deadline."""
    stop = Event()

    def batches() -> Generator[LogBatch]:
        if not busy:
            assert stop.wait(3)
        deadline = monotonic() + 3
        while not stop.is_set() and monotonic() < deadline:
            yield LogBatch((), "busy")

    monkeypatch.setattr(
        Logs, "collect", MagicMock(return_value=_stream_mock(batches(), stop))
    )
    assert peer.run("--log", "/x", "--log-drain-timeout", "0.1") == 2
    assert stop.is_set()
    result = capsys.readouterr()
    assert "drain deadline" in result.err
    assert not json.loads(result.out)["logs_complete"]


@pytest.mark.parametrize(
    "failure",
    [
        KeyboardInterrupt(),
        _record(pid="other"),
        _record(request_id="other"),
        _record("unknown"),
    ],
)
def test_stop_monitoring(peer: _Peer, quiet: Event, failure: object) -> None:
    """Cancellation or invalid process lookup ends all streams locally."""
    peer.start = _record("running")
    peer.replies["p"] = [ConnectionResetError(), failure]
    assert peer.run("--log", "/x") == (
        130 if isinstance(failure, KeyboardInterrupt) else 2
    )
    assert quiet.is_set()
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
    peer: _Peer, quiet: Event, bad: bytes, capsys: pytest.CaptureFixture[str]
) -> None:
    """Malformed log metadata marks only the logs incomplete."""
    peer.replies["follow"] = [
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


@pytest.mark.parametrize(
    "tail", [b"", _CURSOR + _frame("future", len=3) + b"\xff\n\x00"]
)
def test_missing_cursor(peer: _Peer, quiet: Event, tail: bytes) -> None:
    """A missing final cursor leaves log collection incomplete without replay."""
    peer.replies["follow"] = [_stream(tail, "follow")]
    assert peer.run("--log", "/x") == 2
    assert len(peer.paths["follow"]) == 1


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
    for key, value in headers:
        response.headers.add(key, value)
    peer.replies["stdout"] = [response]
    assert peer.run() == 2
    assert not (peer.root / "stdout").read_bytes()
    assert len(peer.paths["stdout"]) == 1


@pytest.mark.parametrize("prefix", [b"", _CURSOR])
def test_nonzero_discovery(peer: _Peer, quiet: Event, prefix: bytes) -> None:
    """A cursor from this response cannot account for a missing log prefix."""
    body = (
        prefix
        + _frame("found", file=1, path="/x", offset=3)
        + _data(3, b"bad", file=1)
        + _CURSOR
    )
    peer.replies["follow"] = [_stream(body, "follow")]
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
    connection.urlopen.side_effect = send
    monkeypatch.setattr(
        "remote_agent._transport._pool", lambda *args, **kwargs: connection
    )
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


def test_follow_invalid_size(peer: _Peer, capsys: pytest.CaptureFixture[str]) -> None:
    """Only follow frames establish live completeness, even with invalid metadata."""
    peer.start = _record("running", pid="a/b%?")
    peer.replies["a%2Fb%25%3F"] = [_record(pid="a/b%?", stdout={"size": -1})]
    peer.replies["stdout"] = [_stream(_data(0, b"ok"))]
    assert peer.run("--stream-timeout", "23") == 1
    assert peer.timeouts == {"stdout": 23, "stderr": 23}
    assert peer.paths["stdout"] == [
        "/v1/processes/a%2Fb%25%3F/stdout?follow=true&offset=0&heartbeat_seconds=5"
    ]
    assert (peer.root / "stdout").read_bytes() == b"ok"
    assert json.loads(capsys.readouterr().out)["stdout_complete"]


def test_final_resume(
    peer: _Peer, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """Resume the final drain from its committed cursor and ignore stale data."""
    reading, stopped = Event(), Event()
    peer.start = _record("running")

    def finish() -> HTTPResponse:
        assert reading.wait(3)
        return _record()

    peer.replies["p"] = [finish]

    def quiet() -> Generator[LogBatch]:
        reading.set()
        assert stopped.wait(3)
        yield LogBatch((LogFound(1, "/x", 0), LogData(1, 0, b"stale", "/x")), "late")

    def interrupted() -> Generator[LogBatch]:
        yield LogBatch((LogFound(1, "/x", 0), LogData(1, 0, b"a", "/x")), "saved")
        raise AgentConnectionError("disconnected during drain")

    tail = LogBatch((LogFound(1, "/x", 1), LogData(1, 1, b"b", "/x")), "end")
    follow = MagicMock(return_value=_stream_mock(quiet(), stopped))
    collect = MagicMock(
        side_effect=[
            _stream_mock(interrupted(), stopped),
            _stream_mock([tail], stopped),
        ]
    )
    monkeypatch.setattr(Logs, "follow", follow)
    monkeypatch.setattr(Logs, "collect", collect)

    assert peer.run("--log", "/x", "--stream-timeout", "23") == 1
    assert stopped.is_set()
    follow.assert_called_once()
    assert follow.call_args.kwargs["read_timeout"] == 23
    assert [c.kwargs.get("cursor") for c in collect.call_args_list] == [None, "saved"]
    assert all(c.kwargs["read_timeout"] == 23 for c in collect.call_args_list)
    assert json.loads(capsys.readouterr().out)["logs_complete"]
    logs = peer.root / "logs"
    assert (logs / "000001").read_bytes() == b"a"
    assert (logs / "000002").read_bytes() == b"b"
    assert not (logs / "000003").exists()


def test_superseded_messages(
    peer: _Peer,
    quiet: Event,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Even messages queued before cancellation belong to the old reader."""
    cancel = live._Attempt.cancel

    def enqueue(attempt: live._Attempt) -> None:
        if attempt.name == "logs" and not quiet.is_set():
            attempt.send("accepted")
            attempt.send(LogBatch((LogFound(1, "/late", 0),), "stale"))
            attempt.send(ValueError("stale failure"))
            attempt.send(None)
        cancel(attempt)

    monkeypatch.setattr(live._Attempt, "cancel", enqueue)
    peer.replies["follow"] = [_stream(_FOUND + _CURSOR, "follow")]
    assert peer.run("--log", "/x") == 1
    assert quiet.is_set()
    assert "stale failure" not in capsys.readouterr().err
    assert "cursor=" not in peer.paths["follow"][0]
    assert json.loads((peer.root / "logs/events.jsonl").read_text()) == {
        "response": 2,
        **json.loads(_FOUND),
    }


@pytest.fixture
def collection(tmp_path: Path) -> live._Collection:
    """Drive the coordinator directly so tests control delivery and time."""
    args = argparse.Namespace(
        results=tmp_path, recovery_timeout=10, log_drain_timeout=20, log=["/x"]
    )
    result = live._Collection(MagicMock(), args, MagicMock(), {})
    result.pid = "p"
    result.logs.directory.mkdir()
    return result


def test_drain_budgets(
    collection: live._Collection,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Handoff retains an outage, and progress and retries retain the drain limit."""
    now = 1
    monkeypatch.setattr(live, "monotonic", lambda: now)
    monkeypatch.setattr(live, "Thread", MagicMock())
    collection._launch("logs")
    job = collection.jobs["logs"]
    collection._receive(job, AgentConnectionError("down"))
    now = 5
    collection._process(MagicMock(state="finished"), first=False)
    collection._receive(job, "accepted")
    assert collection._schedule() == 11
    collection._receive(job, LogBatch((), "quiet"))
    assert collection._schedule() == 25
    now = 19
    collection._receive(job, AgentConnectionError("again"))
    assert collection._schedule() == 25
    assert job.attempt is not None
    collection._receive(job, "accepted")
    now = 25
    collection._schedule()
    assert not collection.jobs
    assert "log drain deadline expired" in capsys.readouterr().err
    assert not collection.summary["logs_complete"]


@pytest.mark.parametrize("target", ["stdout", "000001", "events.jsonl"])
@pytest.mark.parametrize("failure", ["short", "close", "denied"])
def test_local_failure(
    collection: live._Collection,
    target: str,
    failure: str,
) -> None:
    """Do not replay a partially stored frame or advance its resume position."""
    name = "stdout" if target == "stdout" else "logs"
    job = live._Job(name)
    collection.jobs[name] = job
    sibling = live._Job("stderr")
    collection.jobs["stderr"] = sibling
    collection.logs.begin()
    collection.logs.commit(LogBatch((LogFound(1, "/x", 0),), "saved"))
    message = (
        OutputData(0, b"abc")
        if name == "stdout"
        else LogBatch((LogData(1, 0, b"abc", "/x"),), "new")
    )
    original = Path.open

    def opening(path: Path, mode: str) -> object:
        if path.name != target:
            return original(path, mode)
        if failure == "denied":
            raise PermissionError(errno.EACCES, "access denied")
        file = MagicMock()
        file.__enter__.return_value = file

        def write(data: bytes) -> int:
            with original(path, mode) as destination:
                return destination.write(data[:-1] if failure == "short" else data)

        file.write.side_effect = write
        if failure == "close":
            file.__exit__.side_effect = TimeoutError("local close failed")
        return file

    with patch.object(Path, "open", opening):
        collection._receive(job, message)
    assert collection.jobs == {"stderr": sibling}
    collection._receive(sibling, OutputData(0, b"ok"))
    assert (collection.args.results / "stderr").read_bytes() == b"ok"
    assert collection.logs.cursor == "saved"
    assert collection.offsets["stdout"] == 0
    root = collection.args.results if name == "stdout" else collection.logs.directory
    if target == "events.jsonl":
        assert not (root / "000001").exists()
    elif failure == "denied":
        assert not (root / target).exists()
    else:
        assert (root / target).read_bytes() == (b"ab" if failure == "short" else b"abc")
