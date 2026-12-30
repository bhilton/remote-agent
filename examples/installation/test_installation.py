"""Exercise the standalone evaluation credential generator."""

import stat
import subprocess
import sys
from pathlib import Path


def test_private_credentials_are_never_replaced(tmp_path: Path) -> None:
    dest = tmp_path / "credentials"
    command = [
        sys.executable,
        str(Path(__file__).with_name("generate_credentials.py")),
        str(dest),
    ]
    subprocess.run(command, check=True)
    files = {
        "agent/agent.crt",
        "agent/agent.key",
        "agent/client-ca.crt",
        "controller/client.crt",
        "controller/client.key",
        "controller/agent-ca.crt",
    }
    original = {dest / name: (dest / name).read_bytes() for name in files}
    assert set(dest.rglob("*")) == {*original, dest / "agent", dest / "controller"}
    if sys.platform != "win32":
        for path in [dest, *dest.rglob("*")]:
            assert stat.S_IMODE(path.stat().st_mode) == (
                0o700 if path.is_dir() else 0o600
            )
    assert subprocess.run(command).returncode != 0
    assert all(path.read_bytes() == data for path, data in original.items())
