"""Move a single regular file through the published agent API."""

import argparse
import hashlib
import json
import ntpath
import os
import posixpath
import stat
from dataclasses import dataclass
from io import Reader
from pathlib import Path

from recovery import Recovery
from remote_agent import Client, FileInfo, RemoteAgentError, UploadSourceError

_MAX_RECORD = 1024 * 1024


def _record(raw: bytes) -> dict[str, object]:
    if len(raw) > _MAX_RECORD:
        raise ValueError("oversized file metadata")
    obj = json.loads(raw.decode())
    if not isinstance(obj, dict) or type(obj.get("size")) is not int or obj["size"] < 0:
        raise ValueError("invalid file metadata")
    return obj


def _check_path(path: str, reported: str) -> None:
    # The agent cleans paths using the target OS. A leading // can name
    # either a Windows share or a Unix path with redundant separators.
    if reported == path:
        return
    if path.startswith("/") and reported == posixpath.normpath("/" + path.lstrip("/")):
        return
    if ntpath.isabs(path) and reported == ntpath.normpath(path):
        return
    raise ValueError("unexpected remote path")


@dataclass
class _UploadSource:
    file: Reader[bytes]
    recovery: Recovery

    def read(self, size: int = -1, /) -> bytes:
        """Check the deadline after a potentially blocking local read."""
        chunk = self.file.read(size)
        self.recovery.check()
        return chunk


def _upload(client: Client, args: argparse.Namespace) -> dict[str, object]:
    local, remote = args.upload
    path = Path(local)
    source = path.stat()
    if not stat.S_ISREG(source.st_mode):
        raise ValueError("expected regular upload source")
    recovery = Recovery("upload")
    size = source.st_size

    def check(info: os.stat_result) -> None:
        if (
            not os.path.samestat(info, source)
            or info.st_size != size
            or info.st_mtime_ns != source.st_mtime_ns
        ):
            raise ValueError("upload source changed")

    def attempt() -> str:
        check(path.stat())
        with path.open("rb") as file:
            check(os.fstat(file.fileno()))

            try:
                result = client.files.write(
                    remote, _UploadSource(file, recovery), size=size
                )
            except UploadSourceError:
                # The client wraps ValueError from read, including an expired deadline.
                recovery.check()
                raise
            check(os.fstat(file.fileno()))
        _check_path(remote, result.info.path)
        return result.sha256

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


def _download(client: Client, args: argparse.Namespace) -> dict[str, object]:
    remote, local = args.download
    target = Path(local)
    part = Path(local + ".part")
    sidecar = Path(local + ".part.json")
    recovery = Recovery("download")
    if os.path.lexists(target):
        raise FileExistsError(f"{target} already exists")
    saved = _resume_state(args, part, sidecar)

    def inspect() -> FileInfo:
        info = client.files.stat(remote)
        _check_path(remote, info.path)
        if info.type != "file":
            raise ValueError("expected regular file metadata")
        return info

    def mismatch(reason: str) -> None:
        sidecar.write_text(json.dumps({**saved, "mismatch": True}), encoding="utf-8")
        raise ValueError(reason + " mismatch")

    def compare(info: FileInfo) -> None:
        if info.size != saved["size"] or info.modified_at != saved["modified_at"]:
            mismatch("remote metadata")

    initial = recovery.run(args.recovery_timeout, inspect)
    size = initial.size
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
            modified_at=initial.modified_at,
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
        with client.files.read(remote, offset=start) as stream:
            if stream.end_offset != size:
                raise ValueError("invalid download length")
            with part.open("ab") as file:
                for chunk in stream:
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
            checksum = client.files.checksum(remote, read_timeout=args.checksum_timeout)
            _check_path(remote, checksum.path)
        except (RemoteAgentError, ValueError) as exc:
            raise ValueError(
                f"download complete, verification unavailable: {exc}"
            ) from exc
        if checksum.size != size or checksum.sha256 != digest.hexdigest():
            mismatch("SHA-256")
        result["sha256"] = digest.hexdigest()
    # A rename on Unix could replace evidence created during a long transfer.
    os.link(part, target)
    part.unlink()
    sidecar.unlink()
    return result


def transfer(client: Client, args: argparse.Namespace) -> dict[str, object]:
    """Run the selected transfer and summarize verified content only."""
    if args.upload:
        return _upload(client, args)
    return _download(client, args)
