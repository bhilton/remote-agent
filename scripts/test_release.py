"""Exercise release assembly from a clean checkout with the real toolchains."""

import hashlib
import json
import os
import subprocess
import sys
from pathlib import Path
from zipfile import ZipFile

import build_release as release
import pytest


@pytest.mark.parametrize(
    ("option", "value", "version"),
    [
        ("--version", "1.2.3", "1.2.3"),
        ("--tag", "v1.2.3-rc.1", "1.2.3rc1"),
    ],
)
def test_release(tmp_path: Path, option: str, value: str, version: str) -> None:
    """Check the six delivered files independently of the builder."""
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    output = tmp_path / "dist" / version
    subprocess.run(
        [sys.executable, "scripts/build_release.py", option, value, "--output", output],
        check=True,
    )
    wheel = f"remote_agent_client-{version}-py3-none-any.whl"
    targets = {
        ("linux", "amd64"): "remote-agent-linux-amd64",
        ("linux", "arm64"): "remote-agent-linux-arm64",
        ("windows", "amd64"): "remote-agent-windows-amd64.exe",
    }
    files = {wheel, "manifest.json", *targets.values()}
    assert {file.name for file in output.iterdir()} == files | {"SHA256SUMS"}
    digests = {
        name: hashlib.sha256((output / name).read_bytes()).hexdigest() for name in files
    }
    assert sorted((output / "SHA256SUMS").read_text().splitlines()) == sorted(
        f"{digest}  {name}" for name, digest in digests.items()
    )
    manifest = json.loads((output / "manifest.json").read_bytes())
    assert manifest["revision"] == revision
    assert manifest["version"] == version
    assert len(manifest["artifacts"]) == len(targets)
    for entry in manifest["artifacts"]:
        name = targets.pop((entry["os"], entry["arch"]))
        assert entry["filename"] == name and entry["sha256"] == digests[name]
        info = json.loads(
            subprocess.check_output(["go", "version", "-m", "-json", output / name])
        )
        assert info["Path"] == "github.com/bhilton/remote-agent/cmd/remote-agent"
        settings = {s["Key"]: s["Value"] for s in info["Settings"]}
        assert settings["GOOS"] == entry["os"]
        assert settings["GOARCH"] == entry["arch"]
        assert settings["CGO_ENABLED"] == "0"
        assert settings["vcs.revision"] == revision
        assert settings["vcs.modified"] == "false"
    with ZipFile(output / wheel) as archive:
        metadata = archive.read(f"remote_agent_client-{version}.dist-info/METADATA")
        assert f"Version: {version}".encode() in metadata.splitlines()
        assert "remote_agent/py.typed" in archive.namelist()

    if option == "--tag":
        _qualify(output, version)
    elif sys.platform != "win32":
        # The Ubuntu publisher test shadows gh with a POSIX executable.
        _publish(output, version, revision)


def _publish(output: Path, version: str, revision: str) -> None:
    """Exercise the real handoff without creating a public tag or release."""
    tools = output.parent
    gh = tools / "gh"
    gh.write_text(
        """#!/bin/bash
set -eu
echo "$@" >> "$LOG"
if [[ $1 == release ]]; then
    for arg in "$@"; do
        if [[ -f $arg ]]; then cp "$arg" "$UPLOADS/"; fi
    done
fi
"""
    )
    gh.chmod(0o700)
    uploads = tools / "uploads"
    uploads.mkdir()
    log = tools / "calls"
    env = dict(
        os.environ,
        PATH=f"{tools}:{os.environ['PATH']}",
        LOG=str(log),
        UPLOADS=str(uploads),
        GITHUB_SHA=revision,
        GH_TOKEN="offline",
    )
    subprocess.run(
        [
            sys.executable,
            "scripts/publish_release.py",
            "--candidate",
            output,
            "--version",
            version,
            "--checksums-sha256",
            release.digest(output / "SHA256SUMS"),
        ],
        env=env,
        check=True,
    )
    tag, publish = log.read_text().splitlines()
    assert tag.startswith("api ") and f"ref=refs/tags/v{version}" in tag.split()
    assert f"sha={revision}" in tag.split()
    assert publish.startswith(f"release create v{version} ")
    assert "--verify-tag" in publish.split()
    assert {p.name for p in uploads.iterdir()} == {p.name for p in output.iterdir()}
    for path in output.iterdir():
        assert (uploads / path.name).read_bytes() == path.read_bytes()


def _qualify(output: Path, version: str) -> None:
    """Exercise the actual RC files locally without a release workflow."""
    # Capture the trusted digest at assembly, before the candidate changes hands.
    digest = hashlib.sha256((output / "SHA256SUMS").read_bytes()).hexdigest()
    command = [
        sys.executable,
        "scripts/qualify_release.py",
        "--candidate",
        str(output),
        "--version",
        version,
        "--checksums-sha256",
        digest,
    ]
    if sys.platform == "darwin":
        result = subprocess.run(command, capture_output=True, text=True)
        assert result.returncode != 0 and "unsupported" in result.stderr.lower(), result
        return

    # A build can carry the right revision and checksums while the linker
    # supplied the wrong application version. Only a live lookup catches it.
    release.build_agents(output, "1.2.4")
    data = release.manifest(output, version, release.revision())
    (output / "manifest.json").write_text(json.dumps(data), encoding="utf-8")
    sums = output / "SHA256SUMS"
    sums.write_bytes(release.checksums(output, version))
    command[-1] = release.digest(sums)
    # Inherited filters must not prevent the live version check.
    with pytest.MonkeyPatch.context() as patch:
        patch.setenv("GOFLAGS", "-skip=.")
        result = subprocess.run(command, capture_output=True, text=True)
    assert result.returncode != 0
    assert "candidate agent mismatch" in result.stderr + result.stdout, result
