"""Check rejection and cleanup paths using one shared build."""

import json
import shutil
import subprocess
from pathlib import Path
from zipfile import ZipFile

import build_release as release
import pytest

VERSION = "1.2.3"


@pytest.mark.parametrize(
    "value",
    [
        "",
        "1.2",
        "01.2.3",
        "1.02.3",
        "1.2.03",
        "1.2.3rc01",
        "1.2.3RC1",
        "1.2.3-rc.1",
        "1.2.3+local",
        "1.2.٣",
        "1.2.3\n",
    ],
)
def test_aliases(value: str) -> None:
    """Do not let package normalization change the agent pin."""
    with pytest.raises(ValueError):
        release.release_version(value, tag=False)


@pytest.mark.parametrize("value", ["1.2.3", "v1.2.3rc1", "v1.2.3-rc.01", "v1.2.3-rc1"])
def test_tag_aliases(value: str) -> None:
    """Keep the public Go tag syntax distinct from the pin."""
    with pytest.raises(ValueError):
        release.release_version(value, tag=True)


def test_zero() -> None:
    """Zero is canonical on its own, including the prerelease number."""
    assert release.release_version("v0.0.0-rc.0", tag=True) == "0.0.0rc0"


@pytest.fixture(scope="module")
def checkout(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """Keep checkout changes confined to a disposable clone."""
    repo = tmp_path_factory.mktemp("checkout")
    subprocess.run(["git", "clone", "--local", ".", repo], check=True)
    return repo


@pytest.fixture(scope="module")
def built(checkout: Path) -> tuple[Path, str]:
    """Build the real targets once to exercise cross-target inspection."""
    with pytest.MonkeyPatch.context() as patch:
        patch.chdir(checkout)
        output = checkout / "dist" / VERSION
        release.assemble(output, VERSION)
        return output, release.revision()


@pytest.fixture
def staged(built: tuple[Path, str], tmp_path: Path) -> tuple[Path, str]:
    """Give each mutation test its own copy of the shared build."""
    output, commit = built
    return shutil.copytree(output, tmp_path / "stage"), commit


@pytest.mark.parametrize("duplicate", [True, False])
def test_target_coverage(staged: tuple[Path, str], duplicate: bool) -> None:
    """Reject a missing target even if the entry count and hashes look valid."""
    stage, commit = staged
    path = stage / "manifest.json"
    data = json.loads(path.read_bytes())
    entries = data["artifacts"]
    entries.pop()
    if duplicate:
        entries.append(entries[0])
    path.write_text(json.dumps(data))
    (stage / "SHA256SUMS").write_bytes(release.checksums(stage, VERSION))
    with pytest.raises(ValueError, match="manifest"):
        release.validate(stage, VERSION, commit)


def test_swapped_agents(staged: tuple[Path, str]) -> None:
    """A consistently rehashed directory can still contain the wrong binaries."""
    stage, commit = staged
    x86 = stage / "remote-agent-linux-amd64"
    arm = stage / "remote-agent-linux-arm64"
    x86.rename(stage / "swap")
    arm.rename(x86)
    (stage / "swap").rename(arm)
    data = release.manifest(stage, VERSION, commit)
    (stage / "manifest.json").write_text(json.dumps(data))
    (stage / "SHA256SUMS").write_bytes(release.checksums(stage, VERSION))
    with pytest.raises(ValueError, match="Go build"):
        release.validate(stage, VERSION, commit)


@pytest.mark.parametrize("name", ["remote-agent-windows-amd64.exe", "SHA256SUMS"])
def test_corruption(staged: tuple[Path, str], name: str) -> None:
    """Reject damaged bytes before publishing."""
    stage, commit = staged
    (stage / name).write_bytes(b"corrupt")
    with pytest.raises(ValueError, match=r"manifest|checksums"):
        release.validate(stage, VERSION, commit)


@pytest.mark.parametrize("field", ["Version", "Name", "Tag", "marker"])
def test_wheel(built: tuple[Path, str], tmp_path: Path, field: str) -> None:
    """The filename alone cannot establish the wheel's identity."""
    source = next(built[0].glob("*.whl"))
    path = tmp_path / source.name
    with ZipFile(source) as original, ZipFile(path, "w") as altered:
        for name in original.namelist():
            if field == "marker" and name == "remote_agent/py.typed":
                continue
            data = original.read(name)
            if name.endswith(("/METADATA", "/WHEEL")):
                data = data.replace(f"{field}: ".encode(), f"{field}: wrong".encode())
            altered.writestr(name, data)
    with pytest.raises(ValueError, match="invalid wheel"):
        release.check_wheel(path, VERSION)


def test_dirty(checkout: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """Untracked sources can affect the Go build."""
    monkeypatch.chdir(checkout)
    dirty = checkout / "untracked"
    dirty.touch()
    try:
        with pytest.raises(ValueError, match="clean checkout"):
            release.assemble(Path("dist/dirty"), VERSION)
    finally:
        dirty.unlink()


def test_existing(tmp_path: Path) -> None:
    """Even an empty destination belongs to another build."""
    with pytest.raises(FileExistsError):
        release.assemble(tmp_path, VERSION)


def test_failed_build(
    checkout: Path, monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    """A failed tool leaves neither partial output nor staging files."""
    monkeypatch.chdir(checkout)

    def fail(stage: Path, version: str, commit: str) -> None:
        (stage / "partial").touch()
        raise OSError("build failed")

    monkeypatch.setattr(release, "build_wheel", fail)
    with pytest.raises(OSError, match="build failed"):
        release.assemble(tmp_path / VERSION, VERSION)
    assert not list(tmp_path.iterdir())


def test_dangling_destination(tmp_path: Path) -> None:
    """Resolving the last component would incorrectly follow an existing link."""
    link = tmp_path / "release"
    try:
        link.symlink_to(tmp_path / "absent", target_is_directory=True)
    except OSError as exc:
        pytest.skip(f"cannot create a symlink: {exc}")
    with pytest.raises(FileExistsError):
        release.assemble(link, VERSION)


def test_extra_file(staged: tuple[Path, str]) -> None:
    """Refuse to publish unlisted files even when every digest is correct."""
    stage, commit = staged
    (stage / ".gitignore").touch()
    with pytest.raises(ValueError, match="file set"):
        release.validate(stage, VERSION, commit)


def test_agent_build_inputs(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """Check the linker pin and source overrides absent from trimmed build info."""
    monkeypatch.setenv("GOAMD64", "v4")
    monkeypatch.setenv("GOARM64", "v9.0")
    monkeypatch.setenv("GOFLAGS", "-overlay=local.json")
    monkeypatch.setenv("GOWORK", str(tmp_path / "go.work"))
    calls = 0

    def check_build(
        args: list[str | Path], *, env: dict[str, str], check: bool
    ) -> None:
        nonlocal calls
        calls += 1
        assert args[:2] == ["go", "build"] and check
        assert args[args.index("-ldflags") + 1] == (
            "-X github.com/bhilton/remote-agent/internal/buildinfo.Version=1.2.3"
        )
        assert env["GOFLAGS"] == "-mod=readonly"
        assert env["GOWORK"] == "off"
        assert env["GOAMD64"] == "v1"
        assert env["GOARM64"] == "v8.0"

    monkeypatch.setattr(subprocess, "run", check_build)
    release.build_agents(tmp_path, VERSION)
    assert calls == 3
