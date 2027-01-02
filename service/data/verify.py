"""Validate saved outcomes independently of the live trial assertions."""

from collections import Counter
import json
from pathlib import Path
import sys

expected = {
    "early": (0, "get", None, "exited", 23, None),
    "normal": (0, "get", None, "exited", 0, "free"),
    "no_id": (71, "scan", "warming", "stopped", 0, "free"),
    "warming": (72, "get", "warming", "stopped", 0, "free"),
    "ready": (73, "get", "ready", "stopped", 0, "free"),
    "stall": (74, "get", "timeout", "stopped", 0, "free"),
}
for path in map(Path, sys.argv[1:]):
    rows = [json.loads(line) for line in path.read_text().splitlines()]
    assert Counter(r["case"] for r in rows) == {k: 3 for k in expected}
    for r in rows:
        assert (
            tuple(
                r[k]
                for k in ("worker", "lookup", "after_loss", "outcome", "exit", "rebind")
            )
            == expected[r["case"]]
        )
        assert r["peer"] == 0
        assert r["ack"] == ("running" if r["worker"] else None)
        assert (r["os"], r["containment"], r["cleanup"]) in (
            ("linux", "cgroup", "confirmed"),
            ("windows", "job_object", None),
        )
    print(path, len(rows), Counter(r["after_loss"] for r in rows))
