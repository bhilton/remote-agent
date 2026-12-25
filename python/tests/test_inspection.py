"""Check the wire contract, including mixed-version identification."""

from dataclasses import FrozenInstanceError, asdict

import pytest

from remote_agent import ProtocolError
from remote_agent.inspection import _decode

IDENTITY = {"version": "1.0.0", "os": "linux", "arch": "arm64"}
FULL = {
    **IDENTITY,
    "instance_id": "opaque",
    "started_at": "2026-12-24T18:56:22.123456789Z",
    "developer_mode": False,
    "request_index_complete": False,
    "process_containment": "cgroup",
    "process_containment_available": True,
    "process_cleanup_ready": False,
    "boot_id": "",
    "boot_mode": "recovery",
    "os_distribution": "ubuntu",
    "os_version": "26.04",
    "user": "admin",
    "elevated": False,
    "cwd": "/work",
    "state_dir": "/state",
    "temp_dir": "/tmp",
}


def test_snapshot() -> None:
    """Retain observations even if work is blocked and disregard additions."""
    info = _decode({**FULL, "future": {"unknown": 1}})
    assert asdict(info) == FULL
    with pytest.raises(FrozenInstanceError):
        info.version = "other"  # type: ignore[misc]


def test_explicit_utc_offset() -> None:
    """Preserve an explicit UTC offset as supplied by the agent."""
    timestamp = "2026-02-28T05:00:00+00:00"
    assert _decode({**IDENTITY, "started_at": timestamp}).started_at == timestamp


def test_identification_only() -> None:
    """A missing observation is unknown, even for readiness flags."""
    info = _decode(IDENTITY)
    assert asdict(info) == dict.fromkeys(FULL) | IDENTITY


@pytest.mark.parametrize("field", IDENTITY)
def test_missing_identity(field: str) -> None:
    """Every target must identify its release and platform."""
    with pytest.raises(ProtocolError, match=field):
        _decode({k: v for k, v in IDENTITY.items() if k != field})


@pytest.mark.parametrize("field", FULL)
def test_null(field: str) -> None:
    """An explicit null is a protocol violation even for optional fields."""
    with pytest.raises(ProtocolError, match=field):
        _decode({**FULL, field: None})


@pytest.mark.parametrize(
    ("field", "value"),
    [
        ("os", "other"),
        ("arch", "x64"),
        ("version", ""),
        ("instance_id", ""),
        ("instance_id", 1),
        ("started_at", "2026-02-30T05:00:00Z"),
        ("started_at", "2026-02-28T05:00:00"),
        ("started_at", "2026-02-28T05:00:00+01:65"),
        ("started_at", "2026-02-28T05:00:00+12:30"),
        ("process_cleanup_ready", 1),
        ("request_index_complete", "false"),
        ("boot_mode", "rescue"),
        ("process_containment", []),
        ("cwd", ""),
        ("elevated", 0),
    ],
)
def test_invalid_observation(field: str, value: object) -> None:
    """Do not coerce incompatible values or silently discard them."""
    with pytest.raises(ProtocolError, match=field):
        _decode({**FULL, field: value})


def test_non_object() -> None:
    """An inspection reply must be a single object."""
    with pytest.raises(ProtocolError):
        _decode([FULL])
