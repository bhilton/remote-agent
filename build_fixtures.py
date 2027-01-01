"""Build local qualification projects using only uv and the standard library."""

import subprocess
from pathlib import Path
from zipfile import ZipFile, ZIP_DEFLATED
import sys

base = Path(sys.argv[1]).resolve()
proj = base / "project"
wheels = proj / "wheels"
wheels.mkdir(parents=True, exist_ok=True)
names = ["workload_sdk", "sample_dependency"]
for name in names:
    info = f"{name}-1.0.dist-info"
    with ZipFile(wheels / f"{name}-1.0-py3-none-any.whl", "w") as z:
        z.writestr(f"{name}.py", '"""Qualification fixture."""\n')
        z.writestr(
            f"{info}/METADATA", f"Metadata-Version: 2.1\nName: {name}\nVersion: 1.0\n"
        )
        z.writestr(
            f"{info}/WHEEL",
            "Wheel-Version: 1.0\nGenerator: sample\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
        )
        z.writestr(
            f"{info}/RECORD",
            "".join(f"{f},,\n" for f in z.namelist() + [f"{info}/RECORD"]),
        )
(proj / "pyproject.toml").write_text("""[project]
name = "sample"
version = "1.0"
requires-python = ">=3.14"
dependencies = ["workload-sdk", "sample-dependency"]

[tool.uv.sources]
workload-sdk = { path = "wheels/workload_sdk-1.0-py3-none-any.whl" }
sample-dependency = { path = "wheels/sample_dependency-1.0-py3-none-any.whl" }
""")
subprocess.run(
    ["uv", "lock", "--offline", "--no-index", "--python", "3.14"], cwd=proj, check=True
)
for variant in ["one", "two"]:
    with ZipFile(base / f"{variant}.zip", "w") as z:
        z.writestr("plugin.py", f"# {variant}\n")
        for f in [proj / "pyproject.toml", proj / "uv.lock", *wheels.glob("*.whl")]:
            z.write(f, f.relative_to(proj))
python = Path(sys.argv[2])
with ZipFile(base / "python.zip", "w", ZIP_DEFLATED, compresslevel=1) as z:
    for f in python.rglob("*"):
        if f.is_file():
            z.write(f, f.relative_to(python))
