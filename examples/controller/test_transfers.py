"""Exercise standalone file operations against a scripted HTTP peer."""

import hashlib
import io
import json
import os
import socket
from collections.abc import Iterator
from pathlib import Path
from unittest.mock import MagicMock

import pytest
from urllib3 import HTTPConnectionPool, HTTPResponse, Timeout
from urllib3.connection import HTTPConnection
from urllib3.exceptions import ProtocolError, ReadTimeoutError, SSLError

import controller

_AUTH = ["--agent", "https://localhost", "--ca", "ca", "--cert", "cert", "--key", "key"]
_STAT = dict(
    type="file", path="/dump", size=3, modified_at="2026-12-14T10:00:00.123456789Z"
)
_SUM = hashlib.sha256(b"abc").hexdigest()


def _json(**changes: object) -> HTTPResponse:
    raw = json.dumps({**_STAT, **changes}).encode()
    return HTTPResponse(
        body=io.BytesIO(raw),
        headers={"Content-Type": "application/json", "Content-Length": str(len(raw))},
        status=200,
        preload_content=False,
    )


def _body(data: bytes = b"abc", size: int = 3) -> HTTPResponse:
    return HTTPResponse(
        body=io.BytesIO(data),
        headers={
            "Content-Type": "application/octet-stream",
            "Content-Length": str(size),
        },
        status=200,
        preload_content=False,
    )


@pytest.fixture
def pool(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> MagicMock:
    """Intercept connection setup while keeping urllib3 framing and decoding."""
    monkeypatch.chdir(tmp_path)
    p = MagicMock()
    monkeypatch.setattr("remote_agent._transport._pool", lambda *args, **kwargs: p)
    return p


def _download(*args: str) -> int:
    return controller.main([*_AUTH, "--download", "/dump", "out", *args])


def _upload(*args: str) -> int:
    return controller.main([*_AUTH, "--upload", "src", "/dump", *args])


def _seed(size: int = 3) -> None:
    Path("out.part").write_bytes(b"a")
    Path("out.part.json").write_text(
        json.dumps(
            {
                **_STAT,
                "size": size,
                "version": 1,
                "agent": "https://localhost",
                "verification": "metadata",
            }
        )
    )


@pytest.mark.parametrize(
    "opts",
    [
        ["--live"],
        ["--results", "dir"],
        ["--upload", "a", "b"],
        ["--", "prog"],
        ["--checksum-timeout", "nan"],
        ["--stream-timeout", "10"],
        ["--submission-recovery-timeout", "10"],
    ],
)
def test_cli(pool: MagicMock, opts: list[str]) -> None:
    """Transfers run alone with only applicable options."""
    with pytest.raises(SystemExit):
        _download(*opts)
    pool.urlopen.assert_not_called()


def test_short(pool: MagicMock, capsys: pytest.CaptureFixture[str]) -> None:
    """A broken response resumes at the exact committed byte count."""
    pool.urlopen.side_effect = [_json(), _body(b"a"), _json(), _body(b"bc", 2), _json()]
    assert _download() == 0
    assert Path("out").read_bytes() == b"abc"
    assert [c.args[1].split("/")[-1] for c in pool.urlopen.call_args_list] == [
        "stat?path=%2Fdump",
        "content?path=%2Fdump&offset=0",
        "stat?path=%2Fdump",
        "content?path=%2Fdump&offset=1",
        "stat?path=%2Fdump",
    ]
    log = capsys.readouterr()
    assert "lost" in log.err and "recovered" in log.err
    assert json.loads(log.out)["verification"] == "metadata"


@pytest.mark.skipif(
    os.name == "nt", reason="NTFS truncation can allocate the entire prefix"
)
def test_large_offset(pool: MagicMock) -> None:
    """A sparse prefix exercises a 64-bit offset without reading it into memory."""
    offset = 2**32 + 12
    _seed(offset + 1)
    with Path("out.part").open("ab") as f:
        f.truncate(offset)
    pool.urlopen.side_effect = [
        _json(size=offset + 1),
        _body(b"b", 1),
        _json(size=offset + 1),
    ]
    assert _download("--resume") == 0
    assert pool.urlopen.call_args_list[1].args[1].endswith(f"&offset={offset}")
    assert Path("out").stat().st_size == offset + 1


def test_upgrade_and_resume(
    pool: MagicMock, capsys: pytest.CaptureFixture[str]
) -> None:
    """A checksum timeout leaves a complete partial with mandatory verification."""
    _seed()
    pool.urlopen.side_effect = [
        _json(),
        _body(b"bc", 2),
        _json(),
        ReadTimeoutError(pool, "/", "timeout"),
    ]
    assert _download("--verify-sha256", "--resume", "--checksum-timeout", "123") == 2
    assert "unavailable" in capsys.readouterr().err
    assert Path("out.part").read_bytes() == b"abc"
    assert pool.urlopen.call_args.kwargs["timeout"].read_timeout == 123
    pool.urlopen.side_effect = [_json(), _json(), _json(sha256=_SUM)]
    assert _download("--resume") == 0
    assert "checksum" in pool.urlopen.call_args.args[1]
    assert Path("out").read_bytes() == b"abc"


@pytest.mark.parametrize("digest", [True, False])
def test_mismatch(pool: MagicMock, digest: bool) -> None:
    """Neither reverted metadata nor omission of a flag clears a mismatch."""
    pool.urlopen.side_effect = (
        [_json(), _body(), _json(), _json(sha256="0" * 64)]
        if digest
        else [_json(), _body(), _json(modified_at="2026-12-14T10:00:00.123456788Z")]
    )
    assert _download("--verify-sha256") == 2
    pool.reset_mock()
    assert _download("--resume") == 2
    pool.urlopen.assert_not_called()
    assert Path("out.part").read_bytes() == b"abc"
    assert not Path("out").exists()


def test_wrong_source(pool: MagicMock) -> None:
    """An incorrect path cannot invalidate someone else's partial."""
    _seed()
    before = Path("out.part.json").read_bytes()
    assert controller.main([*_AUTH, "--download", "/other", "out", "--resume"]) == 2
    pool.urlopen.assert_not_called()
    assert Path("out.part.json").read_bytes() == before


@pytest.mark.parametrize("name", ["out.part", "out.part.json", "out"])
def test_links(pool: MagicMock, name: str) -> None:
    """Even a dangling destination reserves its name."""
    _seed()
    p = Path(name)
    p.unlink(missing_ok=True)
    try:
        p.symlink_to("out.part.json" if name == "out.part" else "out.part")
    except OSError:
        pytest.skip("symlinks unavailable")
    assert _download("--resume") == 2
    pool.urlopen.assert_not_called()


def test_publication(pool: MagicMock) -> None:
    """A destination created after the initial check must survive."""

    def replies() -> Iterator[HTTPResponse]:
        yield _json()
        yield _body()
        Path("out").write_bytes(b"keep")
        yield _json()

    pool.urlopen.side_effect = replies()
    assert _download() == 2
    assert Path("out").read_bytes() == b"keep"
    assert Path("out.part").read_bytes() == b"abc"


@pytest.mark.parametrize(
    "error",
    [
        SSLError("alert"),
        HTTPResponse(status=500, body=io.BytesIO(), preload_content=False),
        _body(size=1),
        _json(),
        OSError("disk full"),
        KeyboardInterrupt(),
    ],
)
def test_terminal(pool: MagicMock, error: object) -> None:
    """Failures outside transient transport leave the working pair untouched."""
    pool.urlopen.side_effect = [_json(), error]
    assert _download() == (130 if isinstance(error, KeyboardInterrupt) else 2)
    assert pool.urlopen.call_count == 2
    assert Path("out.part").read_bytes() == b""


@pytest.mark.parametrize("data", [b"", b"abc", b"x" * 140000])
def test_repeat_upload(pool: MagicMock, data: bytes) -> None:
    """After losing the commit response send identical bytes again from zero."""
    Path("src").write_bytes(data)

    def accept(*args: object, **kwargs: object) -> HTTPResponse:
        assert kwargs["retries"] is kwargs["redirect"] is False
        chunks = kwargs["body"]
        assert isinstance(chunks, Iterator)
        body = bytearray()
        for chunk in chunks:
            assert len(chunk) <= 65536
            body.extend(chunk)
        assert body == data
        if pool.urlopen.call_count == 1:
            raise ProtocolError("Response ended prematurely")
        return _json(sha256=hashlib.sha256(data).hexdigest(), size=len(data))

    pool.urlopen.side_effect = accept
    assert _upload() == 0
    assert pool.urlopen.call_count == 2


def test_changed_source(pool: MagicMock) -> None:
    """Never retry with different source metadata."""
    Path("src").write_bytes(b"abc")

    def lose(*args: object, **kwargs: object) -> None:
        Path("src").write_bytes(b"new contents")
        raise ProtocolError("Response ended prematurely")

    pool.urlopen.side_effect = lose
    assert _upload() == 2
    assert pool.urlopen.call_count == 1


def test_budget_stat(pool: MagicMock, monkeypatch: pytest.MonkeyPatch) -> None:
    """A successful metadata check cannot extend an outage."""
    clock = 0
    monkeypatch.setattr("recovery.monotonic", lambda: clock)

    def stalled() -> Iterator[HTTPResponse | BaseException]:
        nonlocal clock
        yield _json()
        yield ProtocolError("Response ended prematurely")
        yield _json()
        clock = 5
        yield _body()

    pool.urlopen.side_effect = stalled()
    assert _download("--recovery-timeout", "4") == 2
    assert Path("out.part").read_bytes() == b""


@pytest.mark.parametrize("phase", ["write", "reply"])
def test_budget_upload(
    pool: MagicMock,
    monkeypatch: pytest.MonkeyPatch,
    phase: str,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """Time spent resending the upload counts against the recovery limit."""
    clock = 0
    monkeypatch.setattr("recovery.monotonic", lambda: clock)
    Path("src").write_bytes(b"abc")

    def late(*args: object, **kwargs: object) -> HTTPResponse:
        nonlocal clock
        body = kwargs["body"]
        assert isinstance(body, Iterator)
        if pool.urlopen.call_count == 1:
            assert b"".join(body) == b"abc"
            raise ProtocolError("Response ended prematurely")
        if phase == "write":
            clock = 5
            next(body)
            pytest.fail("late upload")
        assert b"".join(body) == b"abc"
        clock = 5
        return _json(sha256=_SUM)

    pool.urlopen.side_effect = late
    assert _upload("--recovery-timeout", "4") == 2
    assert pool.urlopen.call_count == 2
    assert "upload recovery timeout" in capsys.readouterr().err


def test_blocked_write() -> None:
    """Pin the locked transport's use of the connect timeout for body writes."""
    with HTTPConnectionPool("localhost", timeout=Timeout(connect=0.1, read=1)) as p:
        writer, reader = socket.socketpair()

        class Local(HTTPConnection):
            def connect(self) -> None:
                self.sock = writer
                writer.settimeout(self.timeout)

        p.ConnectionCls = Local
        with writer, reader, pytest.raises(ProtocolError, match="timed out"):
            writer.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 8192)
            p.urlopen("PUT", "/", body=iter([bytes(65536)] * 16), retries=False)


@pytest.mark.parametrize("truncated", [True, False])
def test_metadata_framing(pool: MagicMock, truncated: bool) -> None:
    """A valid JSON prefix must not mask a transport error."""
    raw = json.dumps(_STAT).encode() if truncated else b"{"
    reply = HTTPResponse(
        body=io.BytesIO(raw),
        headers={
            "Content-Type": "application/json",
            "Content-Length": str(len(raw) + int(truncated)),
        },
        status=200,
        preload_content=False,
    )
    pool.urlopen.side_effect = [reply, _json(size=0), _body(b"", 0), _json(size=0)]
    if truncated:
        assert _download() == 0
        assert Path("out").read_bytes() == b""
    else:
        assert _download() == 2
        assert pool.urlopen.call_count == 1


def test_bad_upload_digest(pool: MagicMock) -> None:
    """An incorrect digest is a permanent error even for empty uploads."""
    Path("src").touch()
    pool.urlopen.side_effect = [_json(size=0, sha256=_SUM)]
    assert _upload() == 2
    assert pool.urlopen.call_count == 1


def test_empty_denied(pool: MagicMock) -> None:
    """A failed empty read must not turn into success on resume."""
    for flags in ([], ["--resume"]):
        pool.urlopen.side_effect = [
            _json(size=0),
            HTTPResponse(status=403, body=io.BytesIO(), preload_content=False),
        ]
        assert _download(*flags) == 2
        assert not Path("out").exists()
        assert "content" in pool.urlopen.call_args.args[1]


@pytest.mark.parametrize(
    ("requested", "reported"),
    [
        ("/dir/./dump", "/dir/dump"),
        ("//dir//dump", "/dir/dump"),
        ("C:/dir/./dump", r"C:\dir\dump"),
        ("//server/share/dir/dump", r"\\server\share\dir\dump"),
    ],
)
def test_remote_paths(
    pool: MagicMock, capsys: pytest.CaptureFixture[str], requested: str, reported: str
) -> None:
    """Normalize for the target while reporting the caller's original spelling."""
    pool.urlopen.side_effect = [_json(path=reported), _body(), _json(path=reported)]
    assert controller.main([*_AUTH, "--download", requested, "out"]) == 0
    assert json.loads(capsys.readouterr().out)["path"] == requested


def test_unrelated_path(pool: MagicMock) -> None:
    """An unrelated path must still fail before creating a partial."""
    pool.urlopen.side_effect = [_json(path="/other")]
    assert _download() == 2
    assert not Path("out.part").exists()


def test_unrelated_upload(pool: MagicMock) -> None:
    """A matching digest cannot prove the agent wrote the intended path."""
    Path("src").touch()
    pool.urlopen.side_effect = [
        _json(path="/other", size=0, sha256=hashlib.sha256(b"").hexdigest())
    ]
    assert _upload() == 2
    pool.urlopen.assert_called_once()


def test_unrelated_checksum(pool: MagicMock) -> None:
    """Keep the partial when verification describes a different file."""
    pool.urlopen.side_effect = [
        _json(),
        _body(),
        _json(),
        _json(path="/other", sha256=_SUM),
    ]
    assert _download("--verify-sha256") == 2
    assert pool.urlopen.call_count == 4
    assert Path("out.part").read_bytes() == b"abc"
    assert not Path("out").exists()


def test_stalled_prefix(pool: MagicMock) -> None:
    """A stalled socket must not discard bytes received before the timeout."""
    sender, receiver = socket.socketpair()
    with sender, receiver:
        receiver.settimeout(0.1)
        sender.sendall(b"a")
        stalled = HTTPResponse(
            body=receiver.makefile("rb"),
            headers={"Content-Type": "application/octet-stream", "Content-Length": "3"},
            status=200,
            preload_content=False,
        )
        pool.urlopen.side_effect = [_json(), stalled, _json(), _body(b"bc", 2), _json()]
        assert _download() == 0
    assert pool.urlopen.call_args_list[3].args[1].endswith("&offset=1")
    assert Path("out").read_bytes() == b"abc"


@pytest.mark.parametrize("action", ["--upload", "--download"])
def test_duplicate_transfer(pool: MagicMock, action: str) -> None:
    """Reject a second request before silently dropping the first transfer."""
    with pytest.raises(SystemExit):
        controller.main([*_AUTH, action, "a", "b", action, "c", "d"])
    pool.urlopen.assert_not_called()


@pytest.mark.parametrize("operation", ["upload", "download"])
def test_wrong_media(
    pool: MagicMock, capsys: pytest.CaptureFixture[str], operation: str
) -> None:
    """A digest in a text reply cannot authorize publication or a success summary."""
    response = _json(sha256=_SUM)
    response.headers["Content-Type"] = "text/plain"
    if operation == "upload":
        Path("src").write_bytes(b"abc")

        def accept(*args: object, **kwargs: object) -> HTTPResponse:
            body = kwargs["body"]
            assert isinstance(body, Iterator)
            assert b"".join(body) == b"abc"
            return response

        pool.urlopen.side_effect = accept
        assert _upload() == 2
        pool.urlopen.assert_called_once()
    else:
        pool.urlopen.side_effect = [_json(), _body(), _json(), response]
        assert _download("--verify-sha256") == 2
        assert not Path("out").exists()
        assert Path("out.part").read_bytes() == b"abc"
    assert not capsys.readouterr().out
