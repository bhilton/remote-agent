"""Exercise qualification without rebuilding or running cross-target payloads."""

import json
import os
import subprocess
import sys
from pathlib import Path
from unittest.mock import Mock

import build_release as release
import pytest
import qualify_release as qualifier

VERSION = "1.2.3"
AGENT = "remote-agent-linux-arm64"
WHEEL = release.wheel_name(VERSION)
CASES = [
    "TestPythonClient",
    "TestPythonClient/consumer",
    "TestPythonClient/controller",
    "TestPythonClient/workload",
    "TestPythonClient/workload/failures",
    "TestPythonClient/workload-restart",
]


@pytest.fixture
def candidate(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """Use real inventory and checksum validation with stand-ins for Go and uv."""
    for name in [*release.TARGETS.values(), WHEEL]:
        (tmp_path / name).write_text(name)
    manifest = release.manifest(tmp_path, VERSION, "commit")
    (tmp_path / "manifest.json").write_text(json.dumps(manifest))
    (tmp_path / "SHA256SUMS").write_bytes(release.checksums(tmp_path, VERSION))
    monkeypatch.setattr(release, "revision", lambda: "commit")
    monkeypatch.setattr(release, "check_agent", Mock())
    monkeypatch.setattr(release, "check_wheel", Mock())
    monkeypatch.setattr(subprocess, "check_output", Mock(return_value="linux\narm64\n"))
    monkeypatch.setattr(subprocess, "run", Mock(side_effect=AssertionError))
    return tmp_path


@pytest.mark.parametrize("rehash", [False, True])
def test_tampering(candidate: Path, rehash: bool) -> None:
    """Even consistent replacement checksums must match the separate digest."""
    trusted = release.digest(candidate / "SHA256SUMS")
    (candidate / WHEEL).write_bytes(b"replacement")
    if rehash:
        (candidate / "SHA256SUMS").write_bytes(release.checksums(candidate, VERSION))
    with pytest.raises(ValueError, match="digest" if rehash else "checksums"):
        qualifier.qualify(candidate, VERSION, trusted)


@pytest.mark.parametrize("change", ["extra", "missing", "symlink", "directory"])
def test_inventory(candidate: Path, change: str) -> None:
    """Do not follow links or silently omit unexpected entries when staging."""
    trusted = release.digest(candidate / "SHA256SUMS")
    agent = candidate / AGENT
    if change == "extra":
        (candidate / "extra").touch()
    else:
        agent.unlink()
        if change == "directory":
            agent.mkdir()
        if change == "symlink":
            try:
                agent.symlink_to(candidate / WHEEL)
            except OSError as exc:
                pytest.skip(f"cannot create a symlink: {exc}")
    with pytest.raises(ValueError, match=r"file set|regular"):
        qualifier.qualify(candidate, VERSION, trusted)


def test_inputs(candidate: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """Check the pin, source revision and native host independently."""
    trusted = release.digest(candidate / "SHA256SUMS")
    with pytest.raises(ValueError, match="invalid release version"):
        qualifier.qualify(candidate, "01.2.3", trusted)
    with pytest.raises(ValueError, match="file set"):
        qualifier.qualify(candidate, "1.2.4", trusted)
    monkeypatch.setattr(release, "revision", lambda: "other")
    with pytest.raises(ValueError, match="manifest"):
        qualifier.qualify(candidate, VERSION, trusted)
    monkeypatch.setattr(subprocess, "check_output", Mock(return_value="darwin\narm64"))
    with pytest.raises(ValueError, match="unsupported"):
        qualifier.qualify(candidate, VERSION, trusted)


def test_wrong_target(candidate: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """A supported runner can still leave the intended architecture untested."""
    monkeypatch.setenv("RELEASE_EXPECTED_TARGET", "linux/amd64")
    with pytest.raises(ValueError, match="linux/arm64, want linux/amd64"):
        qualifier.qualify(candidate, VERSION, release.digest(candidate / "SHA256SUMS"))


def _event(name: str, action: str = "pass") -> bytes:
    return json.dumps({"Test": name, "Action": action}).encode() + b"\n"


def test_snapshot(candidate: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """Replace the source after validation and inspect what the harness receives."""
    trusted = release.digest(candidate / "SHA256SUMS")
    validate = release.validate

    def replace(stage: Path, version: str, commit: str) -> None:
        validate(stage, version, commit)
        for name in [AGENT, WHEEL]:
            (candidate / name).write_bytes(b"replacement")

    monkeypatch.setattr(release, "validate", replace)
    for key in [
        "GOFLAGS",
        "GOWORK",
        "GOOS",
        "GOARCH",
        "PYTHONPATH",
        "MYPYPATH",
        "UV_OVERRIDE",
    ]:
        monkeypatch.setenv(key, "override")

    def run(
        args: list[str | Path], *, stdout: int, env: dict[str, str]
    ) -> subprocess.CompletedProcess[bytes]:
        assert env["GOFLAGS"] == "-mod=readonly"
        assert env["GOWORK"] == "off"
        assert env["GOOS"] == "linux" and env["GOARCH"] == "arm64"
        assert env["UV_PYTHON"] == sys.executable
        assert "MYPYPATH" not in env and "PYTHONPATH" not in env
        assert "UV_OVERRIDE" not in env
        assert args[:4] == ["go", "test", "-json", "-count=1"]
        assert args[args.index("-candidate-version") + 1] == VERSION
        for flag, name in [("-candidate-wheel", WHEEL), ("-candidate-agent", AGENT)]:
            path = Path(args[args.index(flag) + 1])
            assert path.is_absolute() and path.name == name
            assert path.read_text() == name
            if os.name != "nt":
                assert os.access(path, os.X_OK) == (name == AGENT)
                assert not os.access(candidate / name, os.X_OK)
        return subprocess.CompletedProcess(args, 0, b"".join(map(_event, CASES)))

    monkeypatch.setattr(subprocess, "run", run)
    monkeypatch.setattr(
        sys,
        "argv",
        [
            "qualify_release.py",
            "--candidate",
            str(candidate),
            "--version",
            VERSION,
            "--checksums-sha256",
            trusted,
        ],
    )
    monkeypatch.setenv("RELEASE_EXPECTED_TARGET", "linux/arm64")
    monkeypatch.setenv("UV_PYTHON", "override")
    qualifier.main()


@pytest.mark.parametrize("missing", CASES)
def test_missing(missing: str) -> None:
    """A successful test command can omit individual cases."""
    with pytest.raises(ValueError, match=missing):
        qualifier.check_results(b"".join(_event(n) for n in CASES if n != missing))


def test_skip() -> None:
    """Even a passing parent can hide a skipped nested test."""
    output = _event("TestPythonClient/consumer/files", "skip")
    with pytest.raises(ValueError, match="skip"):
        qualifier.check_results(output + b"".join(map(_event, CASES)))


def test_exit(
    candidate: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """A failure after all test passes still fails qualification."""
    output = b'{"Action":"output","Output":"build diagnostic"}\n'
    failed = subprocess.CompletedProcess(
        ["go"], 1, output + b"".join(map(_event, CASES))
    )
    monkeypatch.setattr(subprocess, "run", Mock(return_value=failed))
    with pytest.raises(subprocess.CalledProcessError):
        qualifier.qualify(candidate, VERSION, release.digest(candidate / "SHA256SUMS"))
    assert "build diagnostic" in capsys.readouterr().out
