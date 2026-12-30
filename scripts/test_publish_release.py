"""Check publication failures without contacting GitHub."""

import subprocess
from pathlib import Path
from unittest.mock import Mock

import build_release as release
import publish_release as publisher
import pytest


@pytest.fixture
def gh(monkeypatch: pytest.MonkeyPatch) -> Mock:
    """Record every attempted write, including retries."""
    monkeypatch.setenv("GITHUB_SHA", "commit")
    monkeypatch.setattr(release, "revision", lambda: "commit")
    run = Mock()
    monkeypatch.setattr(subprocess, "run", run)
    return run


@pytest.mark.parametrize("version", ["", "v1.2.3", "01.2.3", "1.2.3rc1", "2.0.0"])
def test_invalid_version(gh: Mock, tmp_path: Path, version: str) -> None:
    """Only canonical stable versions compatible with the root module can ship."""
    with pytest.raises(ValueError, match="version"):
        publisher.publish(tmp_path, version, "digest")
    gh.assert_not_called()


def test_wrong_revision(
    gh: Mock, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Do not tag a checkout from a different push."""
    monkeypatch.setenv("GITHUB_SHA", "other")
    with pytest.raises(ValueError, match="revision"):
        publisher.publish(tmp_path, "1.2.3", "digest")
    gh.assert_not_called()


def test_wrong_digest(gh: Mock, tmp_path: Path) -> None:
    """Check the producer's digest before reserving the tag."""
    for name in release.file_names("1.2.3"):
        (tmp_path / name).touch()
    with pytest.raises(ValueError, match="digest mismatch"):
        publisher.publish(tmp_path, "1.2.3", "0" * 64)
    gh.assert_not_called()


@pytest.mark.parametrize("collision", [True, False])
def test_interrupted(
    gh: Mock, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, collision: bool
) -> None:
    """A failed write may have taken effect. Never retry or delete the tag."""
    monkeypatch.setattr(publisher, "snapshot", Mock())
    failure = subprocess.CalledProcessError(1, "gh")
    gh.side_effect = [failure] if collision else [None, failure]
    with pytest.raises(RuntimeError, match="inspect"):
        publisher.publish(tmp_path, "0.2.3", "digest")
    calls = [call.args[0] for call in gh.call_args_list]
    assert len(calls) == (1 if collision else 2)
    assert calls[0] == [
        "gh",
        "api",
        "--method",
        "POST",
        "repos/{owner}/{repo}/git/refs",
        "-f",
        "ref=refs/tags/v0.2.3",
        "-f",
        "sha=commit",
    ]
    if not collision:
        assert calls[1][:4] == ["gh", "release", "create", "v0.2.3"]
        assert "--prerelease" not in calls[1]
        assert "--clobber" not in calls[1]
        for path in calls[1][-6:]:
            assert path.is_absolute() and path.parent != tmp_path
