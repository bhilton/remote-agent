"""Manage files and filesystem capacity on the target."""

import hashlib
import re
from collections.abc import Buffer, Iterator, Sequence
from dataclasses import dataclass
from io import BytesIO, Reader
from typing import TypeGuard, overload
from urllib.parse import quote

from ._fields import _integer, _text, _timestamp
from ._read import ArchiveStream, ReadStream
from ._transport import _NETWORK_ERRORS, Transport
from .errors import AgentError, ConfigurationError, ProtocolError, UploadSourceError


@dataclass(frozen=True, slots=True, kw_only=True)
class FileInfo:
    """Target metadata with the original precision of the UTC timestamp."""

    path: str
    type: str
    size: int
    modified_at: str
    mode: str | None = None
    error: str | None = None


@dataclass(frozen=True, slots=True, kw_only=True)
class WriteResult:
    """Metadata, creation status and verified digest from one upload."""

    info: FileInfo
    created: bool
    sha256: str


@dataclass(frozen=True, slots=True, kw_only=True)
class DirectoryResult:
    """Directory metadata and whether this request created the directory."""

    info: FileInfo
    created: bool


@dataclass(frozen=True, slots=True, kw_only=True)
class FileListing:
    """Entries in target traversal order, including unreadable directories."""

    entries: tuple[FileInfo, ...]

    @property
    def complete(self) -> bool:
        """Whether the agent reported no directory traversal failures."""
        return all(entry.error is None for entry in self.entries)


@dataclass(frozen=True, slots=True, kw_only=True)
class FilesystemSpace:
    """Capacity reported to the agent account, subject to quotas."""

    total_bytes: int
    available_bytes: int


@dataclass(frozen=True, slots=True, kw_only=True)
class FileChecksum:
    """Digest and byte count from the same read of a regular file."""

    path: str
    size: int
    sha256: str


def _valid_path(value: object) -> TypeGuard[str]:
    # JSON escapes can carry lone surrogates that cannot be sent back as UTF-8.
    return (
        isinstance(value, str)
        and bool(value)
        and not re.search(r"[\x00\ud800-\udfff]", value)
    )


def _path(data: dict[str, object]) -> str:
    path = data.get("path")
    if not _valid_path(path):
        raise ProtocolError("missing or invalid path")
    return path


def _capacity(data: dict[str, object], name: str) -> int:
    # Unlike file sizes, capacity counts have no signed int64 bound.
    value = data.get(name)
    if type(value) is not int or value < 0:
        raise ProtocolError(f"missing or invalid {name}")
    return value


def _query(path: str, *, recursive: bool = False) -> str:
    if not _valid_path(path):
        raise ConfigurationError("invalid file path")
    if not isinstance(recursive, bool):
        raise ConfigurationError("recursive must be a boolean")
    return "?path=" + quote(path, safe="") + ("&recursive=true" if recursive else "")


def _info(data: object, *, listing: bool = False, recursive: bool = False) -> FileInfo:
    if not isinstance(data, dict):
        raise ProtocolError("expected file metadata")
    kind = _text(data, "type", "file", "directory", "other", "symlink")
    if kind == "symlink" and not listing:
        raise ProtocolError("unexpected symlink outside listing")
    size = _integer(data, "size")
    if kind != "file" and size:
        raise ProtocolError("nonzero size for a non-regular file")
    error = None
    if "error" in data:
        if not recursive or kind != "directory":
            raise ProtocolError("unexpected listing error")
        error = _text(data, "error")
    mode = _text(data, "mode") if "mode" in data else None
    if mode is not None and not re.fullmatch("[0-7]{4}", mode):
        raise ProtocolError("invalid mode")
    return FileInfo(
        path=_path(data),
        type=kind,
        size=size,
        modified_at=_timestamp(data, "modified_at"),
        mode=mode,
        error=error,
    )


def _upload_query(path: str, create_parents: bool, mode: int | None) -> str:
    query = _query(path)
    if not isinstance(create_parents, bool):
        raise ConfigurationError("create_parents must be a boolean")
    if create_parents:
        query += "&create_parents=true"
    if mode is not None:
        if type(mode) is not int or not 0 <= mode <= 0o777:
            raise ConfigurationError("mode must be an integer from 0 to 0o777")
        query += f"&mode={mode:04o}"
    return query


class Files:
    """Manage target paths through the owning client's HTTPS connection pool."""

    def __init__(self, transport: Transport) -> None:
        self._transport = transport

    def read(self, path: str, *, offset: int = 0) -> ReadStream:
        """Read from a byte offset up to the file size observed at open.

        Keep the source stable across requests and resume from bytes saved.
        """
        return ReadStream(self._transport, "/v1/files/content" + _query(path), offset)

    def archive(
        self, path: str, *, include: Sequence[str] = (), exclude: Sequence[str] = ()
    ) -> ArchiveStream:
        """Stream one tar from a stable tree. Empty includes select all entries."""
        query = _query(path)
        for name, patterns in (("include", include), ("exclude", exclude)):
            if not isinstance(patterns, Sequence) or isinstance(
                patterns, (str, Buffer)
            ):
                raise ConfigurationError(f"expected a sequence of {name} patterns")
            for pattern in patterns:
                if not isinstance(pattern, str):
                    raise ConfigurationError(f"invalid {name} pattern")
                try:
                    query += f"&{name}=" + quote(pattern, safe="")
                except UnicodeEncodeError as exc:
                    raise ConfigurationError(f"invalid {name} pattern") from exc
        return ArchiveStream(self._transport, "/v1/files/archive" + query)

    @overload
    def write(
        self,
        path: str,
        source: bytes,
        *,
        create_parents: bool = False,
        mode: int | None = None,
    ) -> WriteResult: ...

    @overload
    def write(
        self,
        path: str,
        source: Reader[bytes],
        *,
        size: int,
        create_parents: bool = False,
        mode: int | None = None,
    ) -> WriteResult: ...

    def write(
        self,
        path: str,
        source: bytes | Reader[bytes],
        *,
        size: int | None = None,
        create_parents: bool = False,
        mode: int | None = None,
    ) -> WriteResult:
        """Create or replace a file and verify the bytes sent in one request.

        Supply size for a reader, which stays open at the position reached.
        A failed exchange can follow publication on the target.
        """
        query = _upload_query(path, create_parents, mode)
        if isinstance(source, bytes):
            if size is not None:
                raise ConfigurationError("omit size for bytes")
            size = len(source)
            source = BytesIO(source)
        elif not callable(getattr(source, "read", None)):
            raise ConfigurationError("expected bytes or a binary reader")
        if type(size) is not int or not 0 <= size < 2**63:
            raise ConfigurationError("size must be a nonnegative int64")

        remaining = size
        digest = hashlib.sha256()

        def body() -> Iterator[bytes]:
            nonlocal remaining
            while remaining:
                limit = min(remaining, 65536)
                # A reader can itself use HTTP. Its failure says nothing about
                # the agent connection and must not trigger a transport retry.
                try:
                    chunk = source.read(limit)
                except (EOFError, ValueError, *_NETWORK_ERRORS) as exc:
                    raise UploadSourceError("upload read failed") from exc
                if not isinstance(chunk, bytes) or len(chunk) > limit:
                    raise UploadSourceError("invalid upload chunk")
                if not chunk:
                    raise UploadSourceError("premature end of upload source")
                remaining -= len(chunk)
                digest.update(chunk)
                yield chunk

        status, data = self._transport.upload("/v1/files/content" + query, body(), size)
        info = _info(data)
        sha256 = _text(data, "sha256")
        if (
            info.type != "file"
            or remaining
            or info.size != size
            or sha256 != digest.hexdigest()
        ):
            raise ProtocolError("upload verification failed")
        return WriteResult(info=info, created=status == 201, sha256=sha256)

    def stat(self, path: str) -> FileInfo:
        """Describe the target of an absolute path, following symbolic links."""
        return _info(self._transport.file_metadata("/v1/files/stat" + _query(path)))

    def mkdir(self, path: str, *, exclusive: bool = False) -> DirectoryResult:
        """Create missing parents and optionally require a fresh final directory."""
        if not isinstance(exclusive, bool):
            raise ConfigurationError("exclusive must be a boolean")
        status, data = self._transport.mkdir(
            "/v1/files/mkdir" + _query(path), exclusive=exclusive
        )
        info = _info(data)
        if info.type != "directory":
            raise ProtocolError("expected directory metadata")
        return DirectoryResult(info=info, created=status == 201)

    def list(self, path: str, *, recursive: bool = False) -> FileListing:
        """List a directory, following links in the requested path.

        Child links are listed without traversal. Check the result's complete
        property for errors reading nested directories.
        """
        data = self._transport.get_json(
            "/v1/files/list" + _query(path, recursive=recursive)
        )
        entries = data.get("entries")
        if not isinstance(entries, list):
            raise ProtocolError("missing or invalid entries")
        return FileListing(
            entries=tuple(
                _info(entry, listing=True, recursive=recursive) for entry in entries
            )
        )

    def remove(
        self, path: str, *, recursive: bool = False, missing_ok: bool = False
    ) -> None:
        """Remove one path or a tree. A failed removal can leave a partial tree."""
        if not isinstance(missing_ok, bool):
            raise ConfigurationError("missing_ok must be a boolean")
        try:
            self._transport.remove("/v1/files" + _query(path, recursive=recursive))
        except AgentError as exc:
            if not missing_ok or exc.status != 404 or exc.code != "file_not_found":
                raise

    def space(self, path: str) -> FilesystemSpace:
        """Query an existing directory's filesystem without reserving space."""
        data = self._transport.get_json("/v1/files/space" + _query(path))
        return FilesystemSpace(
            total_bytes=_capacity(data, "total_bytes"),
            available_bytes=_capacity(data, "available_bytes"),
        )

    def checksum(self, path: str, *, read_timeout: float | None = None) -> FileChecksum:
        """Compute SHA-256 with an optional read timeout in seconds for this call."""
        data = self._transport.file_metadata(
            "/v1/files/checksum" + _query(path), read_timeout=read_timeout
        )
        digest = _text(data, "sha256")
        if not re.fullmatch("[0-9a-f]{64}", digest):
            raise ProtocolError("invalid sha256")
        return FileChecksum(
            path=_path(data), size=_integer(data, "size"), sha256=digest
        )
