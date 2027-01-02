"""Build local qualification projects using only uv and the standard library."""

import sys
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile

base = Path(sys.argv[1]).resolve()
base.mkdir()
python = Path(sys.argv[2])
with ZipFile(base / "python.zip", "w", ZIP_DEFLATED, compresslevel=1) as z:
    for f in python.rglob("*"):
        if f.is_file():
            z.write(f, f.relative_to(python))
