"""Publish the qualified candidate at the tested push revision."""

import argparse
import os
import subprocess
from pathlib import Path
from tempfile import TemporaryDirectory
from zipfile import BadZipFile

import build_release as release
from qualify_release import snapshot


def publish(candidate: Path, version: str, digest: str) -> None:
    """Reserve a fresh tag and attach only the privately validated files."""
    version = release.release_version(version, tag=False)
    # Go module tags from v2 onward require a matching major version suffix.
    if "rc" in version or not version.startswith(("0.", "1.")):
        raise ValueError(f"unsupported publication version: {version}")
    commit = release.revision()
    if commit != os.environ["GITHUB_SHA"]:
        raise ValueError("checkout revision differs from the push")
    tag = f"v{version}"
    with TemporaryDirectory() as temp:
        stage = Path(temp)
        snapshot(candidate, stage, version, digest, commit)
        try:
            # Release creation can silently reuse a tag pointing at another commit.
            subprocess.run(
                [
                    "gh",
                    "api",
                    "--method",
                    "POST",
                    "repos/{owner}/{repo}/git/refs",
                    "-f",
                    f"ref=refs/tags/{tag}",
                    "-f",
                    f"sha={commit}",
                ],
                check=True,
            )
            subprocess.run(
                [
                    "gh",
                    "release",
                    "create",
                    tag,
                    "--verify-tag",
                    "--title",
                    tag,
                    "--notes",
                    f"Built from {commit}.",
                    *(stage / name for name in sorted(release.file_names(version))),
                ],
                check=True,
            )
        except (OSError, subprocess.CalledProcessError) as exc:
            raise RuntimeError(
                f"inspect the tag and release for {tag} before retrying: {exc}"
            ) from exc


def main() -> None:
    """Read the producer's version and checksum digest separately from the files."""
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--checksums-sha256", required=True)
    args = parser.parse_args()
    try:
        publish(args.candidate, args.version, args.checksums_sha256)
    except (
        ValueError,
        OSError,
        subprocess.CalledProcessError,
        BadZipFile,
        KeyError,
        RuntimeError,
    ) as exc:
        parser.exit(1, f"publication failed: {exc}\n")


if __name__ == "__main__":
    main()
