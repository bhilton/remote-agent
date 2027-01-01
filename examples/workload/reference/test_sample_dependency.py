"""Exercise challenge delivery during concurrent publication."""

from pathlib import Path
from unittest.mock import Mock

import pytest
from sample_dependency import read_marker


def test_publishing_marker(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    """A visible marker can still be locked by a Windows rename."""
    marker = tmp_path / "challenge"
    assert read_marker(marker) is None
    marker.touch()
    read = Mock(side_effect=[PermissionError(), b"token", OSError("disk error")])
    monkeypatch.setattr(Path, "read_bytes", read)
    assert read_marker(marker) is None
    assert read_marker(marker) == b"token"
    with pytest.raises(OSError, match="disk error"):
        read_marker(marker)
