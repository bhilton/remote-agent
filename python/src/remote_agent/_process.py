"""Decode a process observation, including any inline captured bytes."""

from base64 import b64decode
from collections.abc import Mapping
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Literal, cast

from ._start import Capture
from .errors import ConfigurationError, ProtocolError
from .inspection import _check_timestamp

type _State = Literal["accepted", "running", "finished"]
_STATES: tuple[_State, ...] = ("accepted", "running", "finished")


@dataclass(frozen=True, slots=True, kw_only=True)
class CapturedOutput:
    """One file's size and optional prefix. An empty prefix is b"", not None."""

    size: int
    data: bytes | None = field(default=None, repr=False)
    more: bool | None = None


@dataclass(frozen=True, slots=True, kw_only=True)
class InvalidOutput:
    """An unusable capture with any known size retained for later reads."""

    reason: str
    size: int | None = None


@dataclass(frozen=True, slots=True, kw_only=True)
class Stop:
    """A stop request can be recorded even for an ordinary exit."""

    reason: str
    requested_at: str
    forced: bool


@dataclass(frozen=True, slots=True, kw_only=True, repr=False)
class Process:
    """One process observation. Completion alone does not establish cleanup."""

    id: str
    request_id: str | None
    state: _State
    outcome: str | None
    exit_code: int | None
    detail: str | None
    accepted_at: str
    started_at: str | None
    finished_at: str | None
    pid: int | None
    argv: tuple[str, ...] | None
    script_file: str | None
    cwd: str | None
    capture: Capture
    labels: Mapping[str, str]
    stdout: CapturedOutput | InvalidOutput | None
    stderr: CapturedOutput | InvalidOutput | None
    timeout_seconds: int | None
    grace_seconds: int
    leftover_children: str
    stop: Stop | None
    cleanup: str | None
    leftover_children_stopped: int
    interrupt_reason: str | None

    def __post_init__(self) -> None:
        object.__setattr__(self, "labels", MappingProxyType(dict(self.labels)))


@dataclass(frozen=True, slots=True, kw_only=True)
class ProcessPage:
    """One ordered page. Only an absent continuation ends the list."""

    processes: tuple[Process, ...]
    next: str | None


def _text(data: dict[str, object], name: str, *choices: str) -> str:
    value = data.get(name)
    if not isinstance(value, str) or not value or (choices and value not in choices):
        raise ProtocolError(f"missing or invalid {name}")
    return value


def _timestamp(data: dict[str, object], name: str) -> str:
    value = _text(data, name)
    _check_timestamp(value, name)
    return value


def _integer(data: dict[str, object], name: str, minimum: int = 0) -> int:
    value = data.get(name)
    if type(value) is not int or not minimum <= value < 2**63:
        raise ProtocolError(f"missing or invalid {name}")
    return value


def _stop(value: object) -> Stop:
    if not isinstance(value, dict):
        raise ProtocolError("invalid stop")
    forced = value.get("forced")
    if not isinstance(forced, bool):
        raise ProtocolError("invalid stop.forced")
    return Stop(
        reason=_text(value, "reason", "client", "timeout"),
        requested_at=_timestamp(value, "requested_at"),
        forced=forced,
    )


def _capture(value: object) -> Capture:
    if not isinstance(value, dict):
        raise ProtocolError("missing or invalid capture")
    try:
        return Capture(
            stdout=value.get("stdout", "file"), stderr=value.get("stderr", "file")
        )
    except ConfigurationError as exc:
        raise ProtocolError("invalid capture") from exc


def _output(
    data: dict[str, object], name: str, mode: str, include_output: bool
) -> CapturedOutput | InvalidOutput | None:
    if mode != "file":
        if name in data:
            raise ProtocolError(f"unexpected {name}")
        return None
    stream = data.get(name)
    if not isinstance(stream, dict):
        return InvalidOutput(reason=f"missing or invalid {name}")
    try:
        size = _integer(stream, "size")
    except ProtocolError:
        return InvalidOutput(reason=f"missing or invalid {name} size")
    # A later read may be shorter. Preserve the observed size even if
    # the prefix cannot be used to resume collection.
    if not include_output:
        if "data" in stream or "more" in stream:
            return InvalidOutput(reason=f"unexpected {name} prefix", size=size)
        return CapturedOutput(size=size)

    encoded = stream.get("data")
    more = stream.get("more")
    expected = min(size, 65536)
    if (
        not isinstance(encoded, str)
        or len(encoded) != 4 * ((expected + 2) // 3)
        or not isinstance(more, bool)
    ):
        return InvalidOutput(reason=f"invalid {name} prefix", size=size)
    try:
        prefix = b64decode(encoded, validate=True)
    except ValueError:
        return InvalidOutput(reason=f"invalid {name} base64", size=size)
    if len(prefix) != expected or more != (size > expected):
        return InvalidOutput(reason=f"inconsistent {name} prefix", size=size)
    return CapturedOutput(size=size, data=prefix, more=more)


def _argv(data: dict[str, object]) -> tuple[str, ...] | None:
    if ("argv" in data) == ("script_file" in data):
        raise ProtocolError("expected exactly one of argv and script_file")
    if "argv" not in data:
        return None
    args = data["argv"]
    if not isinstance(args, list) or not all(isinstance(arg, str) for arg in args):
        raise ProtocolError("invalid argv")
    if not args or not args[0]:
        raise ProtocolError("missing program in argv")
    return tuple(args)


def _check_state(process: Process) -> None:
    # A failed journal write can lose the start event even for an ordinary exit.
    started = process.started_at is not None
    if started != (process.pid is not None) or (
        process.state != "finished" and started != (process.state == "running")
    ):
        raise ProtocolError("inconsistent started_at or pid")
    if process.leftover_children_stopped and (
        process.state != "finished" or process.leftover_children == "keep"
    ):
        raise ProtocolError("inconsistent leftover_children_stopped")
    if process.state != "finished":
        if any(
            value is not None
            for value in (
                process.outcome,
                process.finished_at,
                process.exit_code,
                process.cleanup,
                process.interrupt_reason,
                process.detail,
            )
        ):
            raise ProtocolError("unexpected result for unfinished process")
        return
    if not process.outcome or not process.finished_at:
        raise ProtocolError("missing outcome or finished_at")
    if process.outcome == "exited" and process.exit_code is None:
        raise ProtocolError("missing exit_code")
    if (
        process.outcome in ("interrupted", "start_failed")
        and process.exit_code is not None
    ):
        raise ProtocolError("unexpected exit_code")
    # A runner that cannot collect the exit status records an interruption
    # with a diagnostic alone. Recovery verdicts supply the reason.
    if process.interrupt_reason and process.outcome in (
        "exited",
        "stopped",
        "timed_out",
        "start_failed",
    ):
        raise ProtocolError("unexpected interrupt_reason")
    if process.outcome == "start_failed" and started:
        raise ProtocolError("unexpected start for start_failed")


def decode_process(data: dict[str, object], *, include_output: bool) -> Process:
    """Validate known fields, preserving future outcomes and interruption reasons."""

    def optional(name: str, *choices: str) -> str | None:
        return _text(data, name, *choices) if name in data else None

    labels = data.get("labels")
    if not isinstance(labels, dict) or any(
        not isinstance(k, str) or not k or "=" in k or not isinstance(v, str)
        for k, v in labels.items()
    ):
        raise ProtocolError("missing or invalid labels")
    capture = _capture(data.get("capture"))
    detail = optional("detail")
    if detail:
        try:
            if len(detail.encode()) > 65536:
                raise ProtocolError("detail exceeds 65536 UTF-8 bytes")
        except UnicodeEncodeError:
            raise ProtocolError("invalid detail") from None
    process = Process(
        id=_text(data, "id"),
        request_id=optional("request_id"),
        state=cast(_State, _text(data, "state", *_STATES)),
        outcome=optional("outcome"),
        exit_code=_integer(data, "exit_code", -(2**63))
        if "exit_code" in data
        else None,
        detail=detail,
        accepted_at=_timestamp(data, "accepted_at"),
        started_at=_timestamp(data, "started_at") if "started_at" in data else None,
        finished_at=_timestamp(data, "finished_at") if "finished_at" in data else None,
        pid=_integer(data, "pid", 1) if "pid" in data else None,
        argv=_argv(data),
        script_file=optional("script_file"),
        cwd=optional("cwd"),
        capture=capture,
        labels=labels,
        stdout=_output(data, "stdout", capture.stdout, include_output),
        stderr=_output(data, "stderr", capture.stderr, include_output),
        timeout_seconds=_integer(data, "timeout_seconds", 1)
        if "timeout_seconds" in data
        else None,
        grace_seconds=_integer(data, "grace_seconds"),
        leftover_children=_text(data, "leftover_children", "stop", "keep"),
        stop=_stop(data["stop"]) if "stop" in data else None,
        cleanup=optional("cleanup", "confirmed", "released", "unconfirmed"),
        leftover_children_stopped=_integer(data, "leftover_children_stopped"),
        interrupt_reason=optional("interrupt_reason"),
    )
    _check_state(process)
    return process


def decode_page(data: dict[str, object], limit: int, after: str | None) -> ProcessPage:
    """Check ordering and progress independently of the number of matches."""
    items = data.get("processes")
    if not isinstance(items, list) or len(items) > limit:
        raise ProtocolError("missing or invalid processes")
    processes = []
    previous = after
    for item in items:
        if not isinstance(item, dict):
            raise ProtocolError("invalid process in page")
        process = decode_process(item, include_output=False)
        if previous is not None and process.id <= previous:
            raise ProtocolError("process IDs out of order")
        processes.append(process)
        previous = process.id

    position = _text(data, "next") if "next" in data else None
    # A filtered record can advance the scan beyond the last match.
    if position is not None and (
        (after is not None and position <= after)
        or (processes and position < processes[-1].id)
    ):
        raise ProtocolError("invalid process continuation")
    return ProcessPage(processes=tuple(processes), next=position)
