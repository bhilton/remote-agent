"""Verify recorded outcomes and recompute comparison medians."""

from hashlib import sha256
from pathlib import Path
from statistics import median
import json
import sys

total = 32 * 1048576
prefix = 8 * 1048576 + 17
hashes = {
    "stable": sha256(b"A" * total).hexdigest(),
    "changed": sha256(b"A" * prefix + b"B" * (total - prefix)).hexdigest(),
    "restart": sha256(b"B" * total).hexdigest(),
}
for path in map(Path, sys.argv[1:]):
    rows = [json.loads(line) for line in path.read_text().splitlines()]
    comparisons = [r for r in rows if r["case"] in ("files", "tar")]
    assert [r["case"] for r in comparisons] == ["files", "tar", "tar", "files"] * 2
    times = []
    for method, size in [("files", 307200), ("tar", 461824)]:
        runs = [r for r in comparisons if r["case"] == method]
        assert all(
            r["count"] == 300 and r["bytes"] == size and r["round"] == i
            for i, r in enumerate(runs)
        )
        times.append(round(median(r["ms"] for r in runs), 2))
    print(path.name, times, "connects", sum(r["connections"] for r in comparisons))
    if "delay" in path.name:
        assert len(rows) == 8
        continue
    assert len(rows) == 17
    events = {r["case"]: r for r in rows}
    assert events["inventory"]["files"] == 305 and events["inventory"]["complete"]
    assert 0 < events["combined"]["discarded"] < 462848
    diag = events["individual"]
    assert diag["optional"] == [404, "file_not_found"]
    assert diag["required"] == (
        [403, "permission_denied"] if diag["os"] == "linux" else [409, "file_in_use"]
    )
    assert events["empty"]["missing"] == ["optional.txt"]
    assert events["repair"]["bytes"] == 7 and events["control"]["count"] == 301
    for case, digest in hashes.items():
        row = events[case]
        assert row["offset"] == (0 if case == "restart" else prefix)
        assert row["received"] + row["offset"] == total
        assert row["sha256"] == digest and row["valid"] == (case != "changed")
    print(events["combined"])
