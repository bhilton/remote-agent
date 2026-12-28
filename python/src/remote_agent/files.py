"""Observe files and filesystem capacity on the target."""

import re
from dataclasses import dataclass
from typing import TypeGuard
from urllib.parse import quote

from ._fields import _integer, _text, _timestamp
from ._transport import Transport
from .errors import ConfigurationError, ProtocolError


@dataclass(frozen=True, slots=True, kw_only=True)
class FileInfo:
    """Target metadata with the original precision of the UTC timestamp."""

    path: str
    type: str
    size: int
    modified_at: str
    mode: str | None = None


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


class Files:
    """Inspect target paths through the owning client's HTTPS connection pool."""

    def __init__(self, transport: Transport) -> None:
        self._transport = transport

    def _get(self, operation: str, path: str) -> dict[str, object]:
        if not _valid_path(path):
            raise ConfigurationError("invalid file path")
        encoded = quote(path, safe="")
        return self._transport.get_json(f"/v1/files/{operation}?path={encoded}")

    def stat(self, path: str) -> FileInfo:
        """Describe the target of an absolute path, following symbolic links."""
        data = self._get("stat", path)
        kind = _text(data, "type", "file", "directory", "other")
        size = _integer(data, "size")
        if kind != "file" and size:
            raise ProtocolError("nonzero size for a non-regular file")
        if "error" in data:
            raise ProtocolError("unexpected listing error in stat response")
        mode = _text(data, "mode") if "mode" in data else None
        if mode is not None and not re.fullmatch("[0-7]{4}", mode):
            raise ProtocolError("invalid mode")
        return FileInfo(
            path=_path(data),
            type=kind,
            size=size,
            modified_at=_timestamp(data, "modified_at"),
            mode=mode,
        )

    def space(self, path: str) -> FilesystemSpace:
        """Query an existing directory's filesystem without reserving space."""
        data = self._get("space", path)
        return FilesystemSpace(
            total_bytes=_capacity(data, "total_bytes"),
            available_bytes=_capacity(data, "available_bytes"),
        )

    def checksum(self, path: str) -> FileChecksum:
        """Ask the target to read the entire file once and compute its SHA-256."""
        data = self._get("checksum", path)
        digest = _text(data, "sha256")
        if not re.fullmatch("[0-9a-f]{64}", digest):
            raise ProtocolError("invalid sha256")
        return FileChecksum(
            path=_path(data), size=_integer(data, "size"), sha256=digest
        )
