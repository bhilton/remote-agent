"""Typed inspection snapshots for current agents and mixed-version recovery."""

import re
from dataclasses import dataclass
from datetime import datetime

from .errors import ProtocolError


@dataclass(frozen=True, slots=True, kw_only=True)
class AgentInfo:
    """Observations from one GET /v1/agent.

    Only version, OS and architecture are needed to identify a release.
    A missing readiness flag is unknown. Verify the target and require a
    nonempty instance ID before authorizing any new command.
    """

    version: str
    os: str
    arch: str
    instance_id: str | None = None
    started_at: str | None = None
    developer_mode: bool | None = None
    request_index_complete: bool | None = None
    process_containment: str | None = None
    process_containment_available: bool | None = None
    process_cleanup_ready: bool | None = None
    boot_id: str | None = None
    boot_mode: str | None = None
    os_distribution: str | None = None
    os_version: str | None = None
    user: str | None = None
    elevated: bool | None = None
    cwd: str | None = None
    state_dir: str | None = None
    temp_dir: str | None = None


def _check_timestamp(value: str) -> None:
    # fromisoformat accepts local times and non-UTC offsets. The API requires UTC.
    if not re.fullmatch(
        r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}"
        r"(?:\.[0-9]+)?(?:Z|\+00:00)",
        value,
    ):
        raise ProtocolError("invalid started_at")
    try:
        datetime.fromisoformat(value)
    except ValueError as exc:
        raise ProtocolError("invalid started_at") from exc


def _decode(data: object) -> AgentInfo:
    if not isinstance(data, dict):
        raise ProtocolError("expected an agent object")

    def text(name: str, *choices: str) -> str:
        value = data.get(name)
        if not isinstance(value, str) or (not value and name != "boot_id"):
            raise ProtocolError(f"missing or invalid {name}")
        if choices and value not in choices:
            raise ProtocolError(f"invalid {name}")
        return value

    def optional(name: str, *choices: str) -> str | None:
        return text(name, *choices) if name in data else None

    def flag(name: str) -> bool | None:
        if name not in data:
            return None
        value = data[name]
        if not isinstance(value, bool):
            raise ProtocolError(f"invalid {name}")
        return value

    started_at = optional("started_at")
    if started_at is not None:
        _check_timestamp(started_at)
    return AgentInfo(
        version=text("version"),
        os=text("os", "linux", "windows", "darwin"),
        arch=text("arch", "amd64", "arm64"),
        instance_id=optional("instance_id"),
        started_at=started_at,
        developer_mode=flag("developer_mode"),
        request_index_complete=flag("request_index_complete"),
        process_containment=optional(
            "process_containment", "cgroup", "process_group", "job_object"
        ),
        process_containment_available=flag("process_containment_available"),
        process_cleanup_ready=flag("process_cleanup_ready"),
        boot_id=optional("boot_id"),
        boot_mode=optional("boot_mode", "normal", "safe", "recovery"),
        os_distribution=optional("os_distribution"),
        os_version=optional("os_version"),
        user=optional("user"),
        elevated=flag("elevated"),
        cwd=optional("cwd"),
        state_dir=optional("state_dir"),
        temp_dir=optional("temp_dir"),
    )
