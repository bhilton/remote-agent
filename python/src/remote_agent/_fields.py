"""Validate common fields in agent replies."""

import re
from datetime import datetime

from .errors import ProtocolError


def _check_timestamp(value: str, name: str) -> None:
    # fromisoformat accepts local times and non-UTC offsets. The API requires UTC.
    if not re.fullmatch(
        r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}"
        r"(?:\.[0-9]+)?(?:Z|\+00:00)",
        value,
    ):
        raise ProtocolError(f"invalid {name}")
    try:
        datetime.fromisoformat(value)
    except ValueError as exc:
        raise ProtocolError(f"invalid {name}") from exc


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
