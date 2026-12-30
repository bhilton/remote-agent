"""Qualify an assembled release on this host against a trusted pin and digest."""

import argparse
import json
import os
import shutil
import subprocess
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from zipfile import BadZipFile

import build_release as release

SUITE = "TestPythonClient"
REQUIRED = {
    SUITE,
    f"{SUITE}/consumer",
    f"{SUITE}/controller",
    f"{SUITE}/workload",
    f"{SUITE}/workload/failures",
    f"{SUITE}/workload-restart",
}


def check_results(output: bytes) -> None:
    """A filtered or skipped Go test can exit successfully without exercising a pin."""
    missing = REQUIRED.copy()
    skipped = set()
    for line in output.splitlines():
        event = json.loads(line)
        if "Output" in event:
            sys.stdout.buffer.write(event["Output"].encode())
        name = event.get("Test", "")
        if event["Action"] == "pass":
            missing.discard(name)
        elif event["Action"] == "skip" and (
            name == SUITE or name.startswith(SUITE + "/")
        ):
            skipped.add(name)
    if skipped:
        raise ValueError(f"skipped tests: {sorted(skipped)}")
    if missing:
        raise ValueError(f"missing passing results: {sorted(missing)}")


def snapshot(source: Path, stage: Path, version: str, digest: str, commit: str) -> None:
    """Validate only the private files that the suite will actually use."""
    if not source.is_dir(follow_symlinks=False) or source.is_junction():
        raise ValueError("expected a candidate directory")
    names = release.file_names(version)
    if {p.name for p in source.iterdir()} != names:
        raise ValueError("unexpected release file set")
    for name in names:
        path = source / name
        if not path.is_file(follow_symlinks=False):
            raise ValueError(f"expected a regular file: {name}")
        shutil.copyfile(path, stage / name)
    if release.digest(stage / "SHA256SUMS") != digest.lower():
        raise ValueError("SHA256SUMS digest mismatch")
    release.validate(stage, version, commit)


def qualify(candidate: Path, version: str, digest: str) -> None:
    """Exercise the supplied agent and wheel using the checkout's native Go suite."""
    version = release.release_version(version, tag=False)
    system, arch = subprocess.check_output(
        ["go", "env", "GOHOSTOS", "GOHOSTARCH"], text=True
    ).split()
    if (system, arch) not in release.TARGETS:
        raise ValueError(f"unsupported qualification host: {system}/{arch}")
    expected = os.environ.get("RELEASE_EXPECTED_TARGET")
    if expected is not None and expected != f"{system}/{arch}":
        raise ValueError(
            f"qualification host mismatch: got {system}/{arch}, want {expected}"
        )
    commit = release.revision()
    with TemporaryDirectory() as temp:
        stage = Path(temp)
        snapshot(candidate, stage, version, digest, commit)
        agent = stage / release.TARGETS[system, arch]
        if system == "linux":
            agent.chmod(0o700)
        result = subprocess.run(
            [
                "go",
                "test",
                "-json",
                "-count=1",
                "-run",
                f"^{SUITE}$",
                "./acceptance",
                "-args",
                "-candidate-agent",
                agent,
                "-candidate-wheel",
                stage / release.wheel_name(version),
                "-candidate-version",
                version,
            ],
            stdout=subprocess.PIPE,
            env={**os.environ, "GOOS": system, "GOARCH": arch},
        )
        check_results(result.stdout)
        result.check_returncode()


def main() -> None:
    """Run the native qualification command from the clean checkout root."""
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--checksums-sha256", required=True)
    args = parser.parse_args()
    # Local filters, overlays and source paths can bypass the installed exercise.
    os.environ.update(GOFLAGS="-mod=readonly", GOWORK="off", UV_PYTHON=sys.executable)
    # UV_OVERRIDE can substitute a different wheel with the same version.
    for key in ("PYTHONPATH", "MYPYPATH", "UV_OVERRIDE", "GOOS", "GOARCH"):
        os.environ.pop(key, None)
    try:
        qualify(args.candidate, args.version, args.checksums_sha256)
    except (
        ValueError,
        OSError,
        subprocess.CalledProcessError,
        BadZipFile,
        KeyError,
    ) as exc:
        parser.exit(1, f"qualification failed: {exc}\n")


if __name__ == "__main__":
    main()
