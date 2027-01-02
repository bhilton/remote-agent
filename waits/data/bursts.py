"""Verify and summarize four five-command bursts for each method."""

import json
from pathlib import Path
from statistics import median

files = sorted(Path(__file__).parent.glob("bursts/*.jsonl"))
assert len(files) == 3
for file in files:
    records = [json.loads(line) for line in file.read_text().splitlines()]
    assert {r["delay"] for r in records} == ({0} if "windows" in file.name else {0, 10})
    for delay in sorted({r["delay"] for r in records}):
        subset = [r for r in records if r["delay"] == delay and r["kind"] == "burst"]
        assert len(subset) == 20
        print(
            file.name, delay, "total, first, median of next four (ms), calls, connects"
        )
        for method in ("poll", "wait", "follow", "getinline", "inline"):
            trials = [r for r in subset if r["method"] == method]
            assert sorted(r["rep"] for r in trials) == list(range(4))
            for trial in trials:
                rows = trial["rows"]
                assert [r["lane"] for r in rows] == list("01234")
                assert all(
                    r["bytes"] == 5 and 0 < r["first"] <= r["end"] < 30 and r["lag"] < 1
                    for r in rows
                )
                assert all(
                    trial[k] == sum(r[k] for r in rows)
                    for k in ("connects", "calls", "received", "sent")
                )
                if method == "inline":
                    assert all(r["calls"] == 1 and r["terminal"] for r in rows)
            print(
                method,
                *(
                    round(1000 * median(metric(t) for t in trials), 1)
                    for metric in (
                        lambda t: t["seconds"],
                        lambda t: t["rows"][0]["end"],
                        lambda t: median(x["end"] for x in t["rows"][1:]),
                    )
                ),
                *(sorted(set(t[k] for t in trials)) for k in ("calls", "connects")),
            )
