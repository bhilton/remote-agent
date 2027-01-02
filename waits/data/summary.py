"""Validate the published matrix and print medians in milliseconds and bytes."""

import json
from collections import Counter
from pathlib import Path
from statistics import median

METHODS = ["poll", "wait", "follow", "getinline", "inline"]


def summarize(rows):
    """Check balance before reporting any values for this network condition."""
    scans = [r for r in rows if r["kind"] == "scan"]
    assert Counter((r["limit"], r["rep"]) for r in scans) == Counter(
        (n, i) for n in [100, 1000] for i in range(4)
    )
    for n in (100, 1000):
        selected = [r for r in scans if r["limit"] == n]
        assert all(
            r["connects"] == 1 and r["calls"] == (52 if n == 100 else 7)
            for r in selected
        )
        print(
            "scan",
            n,
            "median, max (ms), median HTTP bytes",
            round(median(r["seconds"] for r in selected) * 1000, 1),
            round(max(r["seconds"] for r in selected) * 1000, 1),
            median(r["sent"] + r["received"] for r in selected),
        )
    (calibration,) = [r["seconds"] for r in rows if r["kind"] == "calibration"]
    commands = [r for r in rows if "rows" in r]
    lanes = [x for r in commands for x in r["rows"]]
    assert len(rows) == 85 and len(commands) == 76 and len(lanes) == 100
    assert all(
        0 < x["first"] <= x["end"] < 30 and 0 < x["done"] <= x["end"] for x in lanes
    )
    print(
        "inspect mean, lag min/max ms",
        round(calibration * 1000, 2),
        *(round(fn(x["lag"] for x in lanes) * 1000, 2) for fn in (min, max)),
    )
    for method in METHODS:
        group = [r for r in commands if r["method"] == method]
        for r in group:
            assert r["connects"] == len(r["rows"]) * (
                (not r["warm"]) + (method == "follow")
            )
        print(
            method,
            "max lag ms",
            round(max(x["lag"] for r in group for x in r["rows"]) * 1000, 2),
        )
    if "cpu_ms" in rows[0]:
        print(
            "CPU ms, RSS pages min/max, block reads/writes",
            sum(r["cpu_ms"] for r in commands),
            min(r["rss_pages"] for r in commands),
            max(r["rss_pages"] for r in commands),
            sum(r["read_bytes"] for r in commands),
            sum(r["write_bytes"] for r in commands),
        )
    print("kind warm method first done end lag calls connects HTTP-bytes")
    for kind in ("short", "quiet", "noisy"):
        for warm in (False, True):
            for method in METHODS if kind == "short" else METHODS[:3]:
                batches = [
                    r
                    for r in commands
                    if (r["kind"], r["warm"], r["method"]) == (kind, warm, method)
                ]
                assert sorted(b["rep"] for b in batches) == list(
                    range(2 if kind == "quiet" else 4)
                )
                samples = [x for b in batches for x in b["rows"]]
                assert all(
                    len(b["rows"]) == (2 if kind == "noisy" else 1) for b in batches
                )
                assert all(
                    x["bytes"] == (327680 if kind == "noisy" else 5) for x in samples
                )
                if method == "inline":
                    assert all(x["terminal"] for x in samples) and all(
                        b["calls"] == 1 for b in batches
                    )
                print(
                    kind,
                    int(warm),
                    method,
                    *(
                        round(1000 * median(x[k] for x in samples), 1)
                        for k in ("first", "done", "end", "lag")
                    ),
                    *(median(b[k] for b in batches) for k in ("calls", "connects")),
                    median(b["sent"] + b["received"] for b in batches),
                )


files = sorted(Path(__file__).parent.glob("*.jsonl"))
assert len(files) == 3
for file in files:
    data = [json.loads(line) for line in file.read_text().splitlines()]
    assert {r["delay"] for r in data} == ({0} if "windows" in file.name else {0, 10})
    for delay in sorted({r["delay"] for r in data}):
        print(file.name, delay)
        summarize([r for r in data if r["delay"] == delay])
