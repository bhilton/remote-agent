"""Assemble and check a release directory from a clean checkout."""

import argparse
import hashlib
import io
import json
import os
import re
import subprocess
import tarfile
from email.parser import BytesParser
from pathlib import Path
from tempfile import TemporaryDirectory
from zipfile import BadZipFile, ZipFile

MODULE = "github.com/bhilton/remote-agent"
TARGETS = {
    ("linux", "amd64"): "remote-agent-linux-amd64",
    ("linux", "arm64"): "remote-agent-linux-arm64",
    ("windows", "amd64"): "remote-agent-windows-amd64.exe",
}


def release_version(value: str, *, tag: bool) -> str:
    """Accept only canonical spellings before uv can normalize aliases."""
    number = r"(?:0|[1-9][0-9]*)"
    base = rf"{number}\.{number}\.{number}"
    pattern = rf"v{base}(-rc\.{number})?" if tag else rf"{base}(rc{number})?"
    if not re.fullmatch(pattern, value):
        raise ValueError(f"invalid release {'tag' if tag else 'version'}: {value!r}")
    return value.removeprefix("v").replace("-rc.", "rc")


def revision() -> str:
    """Identify a checkout with no pending changes, including untracked files."""
    head = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    if subprocess.check_output(
        ["git", "status", "--porcelain", "--untracked-files=all"]
    ):
        raise ValueError("release requires a clean checkout")
    return head


def build_wheel(stage: Path, version: str, commit: str) -> None:
    """Version just the committed Python sources outside the uv workspace."""
    source = subprocess.check_output(
        ["git", "archive", commit, "python/pyproject.toml", "python/src"]
    )
    with TemporaryDirectory() as temp:
        with tarfile.open(fileobj=io.BytesIO(source)) as archive:
            archive.extractall(temp, filter="data")
        package = Path(temp) / "python"
        subprocess.run(["uv", "version", "--frozen", version], cwd=package, check=True)
        subprocess.run(
            ["uv", "build", "--wheel", "--no-create-gitignore", "--out-dir", stage],
            cwd=package,
            check=True,
        )


def build_agents(stage: Path, version: str) -> None:
    """Link the same version into each cross-compiled executable."""
    for (system, arch), name in TARGETS.items():
        subprocess.run(
            [
                "go",
                "build",
                "-trimpath",
                "-buildvcs=true",
                "-ldflags",
                f"-X {MODULE}/internal/buildinfo.Version={version}",
                "-o",
                stage / name,
                "./cmd/remote-agent",
            ],
            env={
                **os.environ,
                # Overlays and workspaces can replace sources without dirtying Git.
                # A nonempty GOFLAGS also overrides saved go env settings.
                "GOFLAGS": "-mod=readonly",
                "GOWORK": "off",
                # Local CPU tuning must not raise the minimum target CPU.
                "GOAMD64": "v1",
                "GOARM64": "v8.0",
                "GOOS": system,
                "GOARCH": arch,
                "CGO_ENABLED": "0",
            },
            check=True,
        )


def check_wheel(path: Path, version: str) -> None:
    """Check the distribution identity, portability and typing marker."""
    prefix = f"remote_agent_client-{version}.dist-info"
    with ZipFile(path) as archive:
        metadata = BytesParser().parsebytes(archive.read(f"{prefix}/METADATA"))
        wheel = BytesParser().parsebytes(archive.read(f"{prefix}/WHEEL"))
        if (
            metadata.get_all("Name") != ["remote-agent-client"]
            or metadata.get_all("Version") != [version]
            or wheel.get_all("Tag") != ["py3-none-any"]
            or wheel.get("Root-Is-Purelib") != "true"
            or "remote_agent/py.typed" not in archive.namelist()
        ):
            raise ValueError(f"invalid wheel: {path.name}")


def check_agent(path: Path, system: str, arch: str, commit: str) -> None:
    """Read embedded settings without running a foreign executable."""
    info = json.loads(subprocess.check_output(["go", "version", "-m", "-json", path]))
    settings = {item["Key"]: item["Value"] for item in info["Settings"]}
    required = {
        "GOOS": system,
        "GOARCH": arch,
        "CGO_ENABLED": "0",
        "vcs": "git",
        "vcs.revision": commit,
        "vcs.modified": "false",
    }
    if (
        info["Path"] != f"{MODULE}/cmd/remote-agent"
        or not required.items() <= settings.items()
    ):
        raise ValueError(f"unexpected Go build information: {path.name}")


def digest(path: Path) -> str:
    """Hash the delivered bytes."""
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def manifest(stage: Path, version: str, commit: str) -> dict[str, object]:
    """Describe the fixed set of targets in a stable order."""
    return {
        "version": version,
        "revision": commit,
        "artifacts": [
            {
                "os": system,
                "arch": arch,
                "filename": name,
                "sha256": digest(stage / name),
            }
            for (system, arch), name in TARGETS.items()
        ],
    }


def wheel_name(version: str) -> str:
    """Return the canonical filename of the pure Python client wheel."""
    return f"remote_agent_client-{version}-py3-none-any.whl"


def checksums(stage: Path, version: str) -> bytes:
    """Cover the manifest and every payload, excluding the checksum file itself."""
    names = file_names(version) - {"SHA256SUMS"}
    return "".join(
        f"{digest(stage / name)}  {name}\n" for name in sorted(names)
    ).encode()


def file_names(version: str) -> set[str]:
    """Require exactly these files during assembly and qualification."""
    return {*TARGETS.values(), wheel_name(version), "manifest.json", "SHA256SUMS"}


def validate(stage: Path, version: str, commit: str) -> None:
    """Recheck published file identities independently of their recorded hashes."""
    if {p.name for p in stage.iterdir()} != file_names(version):
        raise ValueError("unexpected release file set")
    if json.loads((stage / "manifest.json").read_bytes()) != manifest(
        stage, version, commit
    ):
        raise ValueError("incorrect release manifest")
    if (stage / "SHA256SUMS").read_bytes() != checksums(stage, version):
        raise ValueError("incorrect release checksums")
    check_wheel(stage / wheel_name(version), version)
    for (system, arch), name in TARGETS.items():
        check_agent(stage / name, system, arch, commit)


def assemble(output: Path, version: str) -> None:
    """Publish a complete, verified directory with a single rename."""
    output = output.parent.resolve() / output.name
    if os.path.lexists(output):
        raise FileExistsError(f"destination already exists: {output}")
    root = Path.cwd()
    if output.is_relative_to(root) and root / "dist" not in output.parents:
        raise ValueError("use dist/ or a destination outside the checkout")
    commit = revision()
    output.parent.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(dir=output.parent) as temp:
        stage = Path(temp) / "release"
        stage.mkdir()
        build_wheel(stage, version, commit)
        build_agents(stage, version)
        data = json.dumps(manifest(stage, version, commit), indent=2) + "\n"
        (stage / "manifest.json").write_bytes(data.encode())
        (stage / "SHA256SUMS").write_bytes(checksums(stage, version))
        validate(stage, version, commit)
        if revision() != commit:
            raise ValueError("checkout changed during assembly")
        stage.rename(output)


def main() -> None:
    """Parse one release identifier and a fresh destination."""
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--version")
    source.add_argument("--tag")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    try:
        version = release_version(
            args.version if args.tag is None else args.tag, tag=args.tag is not None
        )
        assemble(args.output, version)
    except (
        ValueError,
        OSError,
        subprocess.CalledProcessError,
        BadZipFile,
        KeyError,
    ) as exc:
        parser.exit(1, f"release failed: {exc}\n")


if __name__ == "__main__":
    main()
