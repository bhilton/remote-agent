"""Insert two bounded scheduling gates, without editing the checkout."""

import json
import sys
from pathlib import Path

base = Path(sys.argv[1]).resolve()
replace = {}
for rel, old, new in [
    (
        "tracker/stop.go",
        "if err := t.requestStop(id); err != nil {",
        'probePause(id, "stop")\n\tif err := t.requestStop(id); err != nil {',
    ),
    (
        "runner/runner.go",
        "return journal.Append(run.outcome(launch))",
        'err = journal.Append(run.outcome(launch))\n\tprobePause(filepath.Base(string(dir)), "runner")\n\treturn err',
    ),
]:
    src = base / "internal" / rel
    out = Path.cwd() / src.name
    body = src.read_text()
    assert body.count(old) == 1
    extra = '"os"' if "tracker" in rel else '"path/filepath"'
    out.write_text(
        body.replace("import (", "import (\n\t" + extra, 1).replace(old, new)
        + """
func probePause(id, gate string) {
    path := "/tmp/phase/" + id + "." + gate
    if err := os.WriteFile(path+".ready", []byte("ready"), 0600); err != nil { panic(err) }
    until := time.Now().Add(20*time.Second)
    for time.Now().Before(until) {
        if _, err := os.Stat(path+".go"); err == nil { return }
        time.Sleep(10*time.Millisecond)
    }
    panic("gate expired")
}
"""
    )
    replace[str(src)] = str(out)
Path("overlay.json").write_text(json.dumps({"Replace": replace}))
for name, port in [("stock", 47326), ("gated", 47327)]:
    Path(name + ".json").write_text(
        json.dumps(
            dict(
                listen=f"127.0.0.1:{port}",
                state_dir=name + "-state",
                tls=dict(
                    certificate="/tmp/phase/creds/agent/agent.crt",
                    private_key="/tmp/phase/creds/agent/agent.key",
                    client_ca="/tmp/phase/creds/agent/client-ca.crt",
                ),
            )
        )
    )
