"""Immutable commands bound to an inspected agent instance."""

import json
from collections.abc import Mapping
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Literal
from uuid import uuid4

from .errors import ConfigurationError


def new_request_id() -> str:
    """Generate a fresh ID once per intended command, retaining it for retries."""
    return str(uuid4())


@dataclass(frozen=True, slots=True, kw_only=True)
class Capture:
    """Choose where the agent directs each output stream."""

    stdout: Literal["file", "discard"] = "file"
    stderr: Literal["file", "discard", "stdout"] = "file"

    def __post_init__(self) -> None:
        if self.stdout not in ("file", "discard"):
            raise ConfigurationError("capture.stdout must be file or discard")
        if self.stderr not in ("file", "discard", "stdout"):
            raise ConfigurationError("capture.stderr must be file, discard or stdout")


def _check_text(name: str, value: str, *, allow_empty: bool = False) -> None:
    if not isinstance(value, str) or (not value and not allow_empty) or "\0" in value:
        raise ConfigurationError(f"invalid {name}")


def _freeze(name: str, values: Mapping[str, str]) -> Mapping[str, str]:
    if not isinstance(values, Mapping):
        raise ConfigurationError(f"{name} must be a mapping")
    copied = dict(values)
    for key, value in copied.items():
        if not isinstance(key, str) or not key or "=" in key:
            raise ConfigurationError(f"invalid {name} key")
        if not isinstance(value, str):
            raise ConfigurationError(f"{name} values must be strings")
        if name == "env" and ("\0" in key or "\0" in value):
            raise ConfigurationError("env must not contain NUL")
    return MappingProxyType(copied)


def _seconds(name: str, value: int | None, minimum: int, maximum: int) -> None:
    if value is not None and (
        type(value) is not int or not minimum <= value <= maximum
    ):
        raise ConfigurationError(
            f"{name} must be an integer from {minimum} to {maximum}"
        )


@dataclass(frozen=True, slots=True, kw_only=True, repr=False)
class StartRequest:
    """One command and its replay identity, independent of response preferences.

    Supply either a direct argument list or shell text. The agent checks paths
    and program lookup rules because its operating system can differ from ours.
    On Unix the agent derives the initial PWD from a supplied cwd unless env
    sets PWD explicitly, even to an empty string. A shell may change it.
    """

    request_id: str
    expected_instance_id: str
    argv: list[str] | tuple[str, ...] | None = None
    script: str | None = None
    cwd: str | None = None
    env: Mapping[str, str] | None = None
    capture: Capture | None = None
    labels: Mapping[str, str] | None = None
    timeout_seconds: int | None = None
    grace_seconds: int | None = None
    leftover_children: Literal["stop", "keep"] | None = None
    _encoded: bytes = field(init=False, compare=False)

    def __post_init__(self) -> None:
        if not isinstance(self.request_id, str) or not self.request_id:
            raise ConfigurationError("request_id must be a nonempty string")
        if (
            not isinstance(self.expected_instance_id, str)
            or not self.expected_instance_id
        ):
            raise ConfigurationError("expected_instance_id must be a nonempty string")
        if (self.argv is None) == (self.script is None):
            raise ConfigurationError("supply exactly one of argv or script")
        if self.argv is not None:
            if not isinstance(self.argv, (list, tuple)) or not self.argv:
                raise ConfigurationError("argv must be a nonempty list or tuple")
            args = tuple(self.argv)
            for index, arg in enumerate(args):
                _check_text("argv", arg, allow_empty=index > 0)
            object.__setattr__(self, "argv", args)
        if self.script is not None:
            _check_text("script", self.script)
        if self.cwd is not None:
            _check_text("cwd", self.cwd)
        if self.env is not None:
            object.__setattr__(self, "env", _freeze("env", self.env))
        if self.labels is not None:
            object.__setattr__(self, "labels", _freeze("labels", self.labels))
        if self.capture is not None:
            if not isinstance(self.capture, Capture):
                raise ConfigurationError("capture must be a Capture")
            copy = Capture(stdout=self.capture.stdout, stderr=self.capture.stderr)
            object.__setattr__(self, "capture", copy)
        if self.leftover_children not in (None, "stop", "keep"):
            raise ConfigurationError("leftover_children must be stop or keep")
        _seconds("timeout_seconds", self.timeout_seconds, 1, 315360000)
        _seconds("grace_seconds", self.grace_seconds, 0, 86400)

        try:
            if len(self.request_id.encode()) > 128:
                raise ConfigurationError("request_id exceeds 128 UTF-8 bytes")
            encoded = self._encode()
        except UnicodeEncodeError:
            # Escaped lone surrogates would silently become replacement characters.
            raise ConfigurationError("request contains invalid Unicode") from None
        if len(encoded) > 16 * 1024 * 1024:
            raise ConfigurationError("start request exceeds 16 MiB")
        object.__setattr__(self, "_encoded", encoded)

    def _encode(self) -> bytes:
        fields: dict[str, object] = {
            "request_id": self.request_id,
            "expected_instance_id": self.expected_instance_id,
            "argv": self.argv,
            "script": self.script,
            "cwd": self.cwd,
            "timeout_seconds": self.timeout_seconds,
            "grace_seconds": self.grace_seconds,
            "leftover_children": self.leftover_children,
        }
        if self.env is not None:
            fields["env"] = dict(self.env)
        if self.labels is not None:
            fields["labels"] = dict(self.labels)
        if self.capture is not None:
            fields["capture"] = {
                "stdout": self.capture.stdout,
                "stderr": self.capture.stderr,
            }
        body = {key: value for key, value in fields.items() if value is not None}
        return json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode()
