"""Package the reference plugin and its two local wheels on the publisher."""

import argparse
import hashlib
import shutil
import subprocess
import tempfile
from pathlib import Path
from zipfile import ZipFile

SOURCE = Path(__file__).resolve().parent


def build_wheel(root: Path, name: str) -> None:
    """Use the repository's uv backend without installing it on the target."""
    package = root / name
    module = package / "src" / name
    module.mkdir(parents=True)
    shutil.copyfile(SOURCE / f"{name}.py", module / "__init__.py")
    if name == "sample_dependency":
        (module / "__main__.py").write_text(
            "from . import main\nmain()\n", encoding="utf-8"
        )
    (package / "pyproject.toml").write_text(
        f"""[project]
name = "{name.replace("_", "-")}"
version = "1.0"
requires-python = ">=3.14"

[build-system]
requires = ["uv_build>=0.14.0,<0.15.0"]
build-backend = "uv_build"
""",
        encoding="utf-8",
    )
    subprocess.run(
        ["uv", "build", "--offline", "--wheel", "-o", str(root / "wheels")],
        cwd=package,
        check=True,
    )


def project_zip(dest: Path) -> None:
    """Keep the published project and its lock independent of the checkout."""
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        build_wheel(root, "workload_sdk")
        build_wheel(root, "sample_dependency")
        project = root / "pyproject.toml"
        project.write_text(
            """[project]
name = "sample"
version = "1.0"
requires-python = ">=3.14"
dependencies = ["workload-sdk", "sample-dependency"]

[tool.uv.sources]
workload-sdk = { path = "wheels/workload_sdk-1.0-py3-none-any.whl" }
sample-dependency = { path = "wheels/sample_dependency-1.0-py3-none-any.whl" }
""",
            encoding="utf-8",
        )
        subprocess.run(
            ["uv", "lock", "--offline", "--no-index", "--python", "3.14"],
            cwd=root,
            check=True,
        )
        with ZipFile(dest, "x") as archive:
            archive.write(SOURCE / "plugin.py", "plugin.py")
            for item in (
                project,
                root / "uv.lock",
                *sorted((root / "wheels").glob("*.whl")),
            ):
                archive.write(item, item.relative_to(root))


def digest(path: Path) -> str:
    """Hash the exact bytes served by the publisher."""
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def main() -> None:
    """Add project.zip and workload.yaml beside a target uv and python.zip."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument(
        "target", choices=("linux/arm64", "linux/amd64", "windows/amd64")
    )
    args = parser.parse_args()
    root: Path = args.directory
    project_zip(root / "project.zip")
    lines = [
        "version: 1",
        f"target: {args.target}",
        "entry: plugin.py",
        "dependency: sample_dependency",
    ]
    for key, name in (
        ("uv", "uv"),
        ("python", "python.zip"),
        ("project", "project.zip"),
    ):
        path = root / name
        lines.append(
            f"{key}: {{url: {name}, bytes: {path.stat().st_size}, "
            f"sha256: {digest(path)}}}"
        )
    manifest = root / "workload.yaml"
    with manifest.open("x", encoding="utf-8") as output:
        output.write("\n".join(lines) + "\n")
    print(digest(manifest))


if __name__ == "__main__":
    main()
