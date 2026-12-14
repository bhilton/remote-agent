"""Move a single regular file through the published agent API."""

import argparse
import hashlib
import json
import ntpath
import os
import posixpath
import re
import stat
import sys
from collections.abc import Callable, Iterator
from datetime import datetime
from math import inf
from pathlib import Path
from time import monotonic, sleep
from urllib.parse import urlencode

from urllib3 import HTTPSConnectionPool, Timeout
from urllib3.exceptions import HTTPError
from urllib3.response import BaseHTTPResponse

from recovery import Backoff, transient

_CHUNK = 65536
_MAX_RECORD = 1024 * 1024


class _Recovery(Backoff):
    def check(self) -> None:
        if self.deadline != inf and monotonic() >= self.deadline:
            raise ValueError(f"{self.name} recovery timeout")

    def progress(self) -> None:
        self.check()
        if self.ceiling:
            print(f"{self.name} recovered", file=sys.stderr)
            self.reset()

    def run[T](self, limit: float, attempt: Callable[[], T]) -> T:
        while True:
            self.check()
            try:
                result = attempt()
                self.check()
                return result
            except HTTPError as exc:
                if not transient(exc):
                    raise
                if not self.ceiling:
                    print(f"{self.name} connection lost: {exc}", file=sys.stderr)
                self.lost(limit, monotonic())
                sleep(max(0, min(self.retry, self.deadline) - monotonic()))


def _url(operation: str, path: str, **query: int) -> str:
    return "/v1/files/" + operation + "?" + urlencode({"path": path, **query})


def _headers(
    response: BaseHTTPResponse, media: str, statuses: tuple[int, ...] = (200,)
) -> None:
    if response.status not in statuses:
        raise ValueError(f"HTTP {response.status}")
    headers = response.headers
    if (
        headers.get("Content-Type", "").partition(";")[0].strip().lower() != media
        or headers.get("Content-Encoding", "identity").lower() != "identity"
    ):
        raise ValueError(f"expected unencoded {media}")


def _record(raw: bytes) -> dict[str, object]:
    if len(raw) > _MAX_RECORD:
        raise ValueError("oversized file metadata")
    obj = json.loads(raw.decode())
    if not isinstance(obj, dict) or type(obj.get("size")) is not int or obj["size"] < 0:
        raise ValueError("invalid file metadata")
    return obj


def _matches_path(path: str, reported: object) -> bool:
    # The agent cleans paths using the target OS. A leading // can name
    # either a Windows share or a Unix path with redundant separators.
    if reported == path:
        return True
    if path.startswith("/") and reported == posixpath.normpath("/" + path.lstrip("/")):
        return True
    return ntpath.isabs(path) and reported == ntpath.normpath(path)


def _metadata(
    response: BaseHTTPResponse, path: str, operation: str
) -> dict[str, object]:
    _headers(
        response, "application/json", (200, 201) if operation == "upload" else (200,)
    )
    # A single bounded read may return valid JSON before urllib3 discovers
    # that the response ended short. Read through the framing boundary.
    raw = bytearray()
    for chunk in response.stream(_CHUNK, decode_content=False):
        raw.extend(chunk)
        if len(raw) > _MAX_RECORD:
            raise ValueError("oversized file metadata")
    info = _record(bytes(raw))
    if not _matches_path(path, info.get("path")):
        raise ValueError("unexpected remote path")
    if operation != "checksum":
        when = info.get("modified_at")
        if (
            info.get("type") != "file"
            or not isinstance(when, str)
            or datetime.fromisoformat(when).tzinfo is None
        ):
            raise ValueError("expected regular file metadata")
    if operation != "stat":
        digest = info.get("sha256")
        if not isinstance(digest, str) or not re.fullmatch("[0-9a-f]{64}", digest):
            raise ValueError("invalid SHA-256 digest")
    return info


def _upload(pool: HTTPSConnectionPool, args: argparse.Namespace) -> dict[str, object]:
    local, remote = args.upload
    path = Path(local)
    source = path.stat()
    if not stat.S_ISREG(source.st_mode):
        raise ValueError("expected regular upload source")
    recovery = _Recovery("upload")
    size = source.st_size

    def check(info: os.stat_result) -> None:
        if (
            not os.path.samestat(info, source)
            or info.st_size != size
            or info.st_mtime_ns != source.st_mtime_ns
        ):
            raise ValueError("upload source changed")

    def attempt() -> str:
        digest = hashlib.sha256()
        check(path.stat())
        with path.open("rb") as file:
            check(os.fstat(file.fileno()))

            def body() -> Iterator[bytes]:
                remaining = size
                while remaining:
                    # urllib3 wraps OSError from a body iterator as a transport error.
                    try:
                        chunk = file.read(min(remaining, _CHUNK))
                    except OSError as exc:
                        raise ValueError(f"upload read failed: {exc}") from exc
                    if not chunk:
                        raise ValueError("upload source shortened")
                    recovery.check()
                    remaining -= len(chunk)
                    digest.update(chunk)
                    yield chunk

            with pool.urlopen(
                "PUT",
                _url("content", remote),
                headers={
                    "Content-Type": "application/octet-stream",
                    "Content-Length": str(size),
                },
                body=body(),
                retries=False,
                redirect=False,
                preload_content=False,
            ) as response:
                info = _metadata(response, remote, "upload")
            check(os.fstat(file.fileno()))
        recovery.check()
        if size != info["size"] or digest.hexdigest() != info["sha256"]:
            raise ValueError("upload size or SHA-256 mismatch")
        return digest.hexdigest()

    sha = recovery.run(args.recovery_timeout, attempt)
    recovery.progress()
    return dict(
        operation="upload", path=remote, size=size, verification="sha256", sha256=sha
    )


def _resume_state(
    args: argparse.Namespace, part: Path, sidecar: Path
) -> dict[str, object]:
    if not args.resume:
        if os.path.lexists(part) or os.path.lexists(sidecar):
            raise FileExistsError("working files already exist")
        return {}

    if not all(p.is_file(follow_symlinks=False) for p in (sidecar, part)):
        raise ValueError("expected two regular resume files")
    with sidecar.open("rb") as f:
        saved = _record(f.read(_MAX_RECORD + 1))
    if (
        type(saved.get("version")) is not int
        or saved["version"] != 1
        or saved.get("agent") != args.agent.rstrip("/")
        or saved.get("path") != args.download[0]
        or saved.get("mismatch", False) is not False
        or saved.get("verification") not in ("metadata", "sha256")
        or not isinstance(saved.get("modified_at"), str)
    ):
        raise ValueError("incompatible or mismatched partial download")
    return saved


def _download(pool: HTTPSConnectionPool, args: argparse.Namespace) -> dict[str, object]:
    remote, local = args.download
    target = Path(local)
    part = Path(local + ".part")
    sidecar = Path(local + ".part.json")
    recovery = _Recovery("download")
    if os.path.lexists(target):
        raise FileExistsError(f"{target} already exists")
    saved = _resume_state(args, part, sidecar)

    def inspect() -> dict[str, object]:
        with pool.urlopen(
            "GET",
            _url("stat", remote),
            preload_content=False,
            retries=False,
            redirect=False,
        ) as response:
            return _metadata(response, remote, "stat")

    def mismatch(reason: str) -> None:
        sidecar.write_text(json.dumps({**saved, "mismatch": True}), encoding="utf-8")
        raise ValueError(reason + " mismatch")

    def compare(info: dict[str, object]) -> None:
        if any(info[key] != saved[key] for key in ("size", "modified_at")):
            mismatch("remote metadata")

    initial = recovery.run(args.recovery_timeout, inspect)
    size = initial["size"]
    assert isinstance(size, int)
    verify = args.verify_sha256 or saved.get("verification") == "sha256"
    verification = "sha256" if verify else "metadata"
    if args.resume:
        compare(initial)
        offset = part.stat().st_size
        if offset > size:
            raise ValueError("partial larger than source")
        if saved["verification"] != verification:
            saved["verification"] = verification
            sidecar.write_text(json.dumps(saved), encoding="utf-8")
    else:
        saved = dict(
            agent=args.agent.rstrip("/"),
            path=remote,
            version=1,
            size=size,
            modified_at=initial["modified_at"],
            verification=verification,
        )
        with sidecar.open("x", encoding="utf-8") as state:
            json.dump(saved, state)
        part.touch(exist_ok=False)
        offset = 0
    digest = hashlib.sha256() if verify else None
    if digest and offset:
        with part.open("rb") as prefix:
            digest = hashlib.file_digest(prefix, "sha256")

    needs_stat = False

    def fetch() -> None:
        nonlocal needs_stat
        start = offset
        if needs_stat:
            info = inspect()
            recovery.check()
            compare(info)
            start = part.stat().st_size
        needs_stat = True
        with pool.urlopen(
            "GET",
            _url("content", remote, offset=start),
            preload_content=False,
            retries=False,
            redirect=False,
        ) as response:
            _headers(response, "application/octet-stream")
            if (
                response.headers.get("Content-Length") != str(size - start)
                or "Transfer-Encoding" in response.headers
            ):
                raise ValueError("invalid download length")
            with part.open("ab") as file:
                # A buffered read can lose a partial chunk when the next
                # socket read stalls. Commit available bytes before waiting.
                while chunk := response.read1(_CHUNK, decode_content=False):
                    recovery.check()
                    if file.write(chunk) != len(chunk):
                        raise OSError("short local write")
                    if digest:
                        digest.update(chunk)
                    recovery.progress()

    # A stat alone cannot prove even an empty source is readable.
    if not offset or offset < size:
        recovery.run(args.recovery_timeout, fetch)
    if part.stat().st_size != size:
        raise ValueError("incomplete local download")
    compare(recovery.run(args.recovery_timeout, inspect))
    recovery.progress()
    result = dict(
        operation="download",
        path=remote,
        size=size,
        resumed_from=offset,
        verification=verification,
    )
    if digest:
        try:
            with pool.urlopen(
                "GET",
                _url("checksum", remote),
                timeout=Timeout(
                    connect=args.connect_timeout, read=args.checksum_timeout
                ),
                retries=False,
                redirect=False,
                preload_content=False,
            ) as response:
                checksum = _metadata(response, remote, "checksum")
        except (OSError, HTTPError, ValueError) as exc:
            raise ValueError(
                f"download complete, verification unavailable: {exc}"
            ) from exc
        if checksum["size"] != size or checksum["sha256"] != digest.hexdigest():
            mismatch("SHA-256")
        result["sha256"] = digest.hexdigest()
    # A rename on Unix could replace evidence created during a long transfer.
    os.link(part, target)
    part.unlink()
    sidecar.unlink()
    return result


def transfer(pool: HTTPSConnectionPool, args: argparse.Namespace) -> dict[str, object]:
    """Run the selected transfer and summarize verified content only."""
    if args.upload:
        return _upload(pool, args)
    return _download(pool, args)
