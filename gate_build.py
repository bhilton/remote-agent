"""Block just after successful creation for observer-controlled runner loss."""
from pathlib import Path
import json
import subprocess

path=Path("internal/runner/launch_windows.go").resolve()
text=path.read_text()
anchor="return &proc, nil"
assert text.count(anchor)==1
tmp=Path("trial/launch_windows.go").resolve()
tmp.write_text(text.replace(anchor,"holdProbe(cmd.Dir,proc.ProcessId)\n"+anchor))
Path("trial/overlay.json").write_text(json.dumps({"Replace":{str(path):str(tmp)}}))
subprocess.run(["go","build","-overlay","trial/overlay.json","-o","trial/gated.exe","./cmd/remote-agent"],check=True)
