"""Validate every matched Windows rename trial and summarize each job in ms."""

import json
import sys
from itertools import product
from pathlib import Path
from statistics import median

MODES = ("base", "loop", "call")
WRITES = {"atomic": 200, "durable": 200, "held": 4, "peer": 1, "after": 1}


def _load(path):
    expected = {
        (kind, mode, r, group)
        for kind, mode in product(WRITES, MODES)
        for r, group in (
            product(range(12), range(4)) if WRITES[kind] == 200 else [(0, 0)]
        )
    }
    traces = {}
    with path.open(encoding="utf-8") as stream:
        for line in stream:
            if not line.startswith("TRACE "):
                continue
            trace = json.loads(line[6:])
            key = (trace["Kind"], trace["Mode"], trace["Round"], trace["Group"])
            if key not in expected:
                raise ValueError(f"{path} unexpected or duplicate trace {key}")
            expected.remove(key)
            kind = key[0]
            if len(trace["Rows"]) != WRITES[kind] or trace["Span"] < 0:
                raise ValueError(f"{path} invalid size or span {key}")
            for row in trace["Rows"]:
                attempts, denied, failed = row["Attempts"], row["Denied"], row["Failed"]
                if not (
                    type(attempts) is int
                    and type(denied) is int
                    and type(failed) is bool
                    and attempts >= 1
                    and denied == attempts - int(not failed)
                    and 0 <= row["Wait"] <= row["Elapsed"]
                    and (WRITES[kind] == 200 or failed == (kind == "held"))
                ):
                    raise ValueError(f"{path} invalid outcome {key} {row}")
            traces[key] = trace
    if expected:
        raise ValueError(
            f"{path} missing {len(expected)} traces including {min(expected)}"
        )
    return traces


def _tails(values):
    values = sorted(values)
    # Nearest rank: ceil(0.99 * n) - 1 in zero-based indexing.
    return [values[-1 - len(values) // 100], values[-1]]


def _report(path):
    traces = _load(path)
    print(path.parent)
    print("kind mode writes retried failed e99 eMax w99 wMax medSpan wins/pairs (ms)")
    for kind, mode in product(WRITES, MODES):
        cases = [t for k, t in traces.items() if k[:2] == (kind, mode)]
        rows = [row for case in cases for row in case["Rows"]]
        times = _tails(r["Elapsed"] for r in rows) + _tails(r["Wait"] for r in rows)
        times.append(median(t["Span"] for t in cases))
        wins = sum(
            t["Span"] < traces[kind, "base", t["Round"], t["Group"]]["Span"]
            for t in cases
        )
        print(
            kind,
            mode,
            len(rows),
            sum(r["Attempts"] > 1 for r in rows),
            sum(r["Failed"] for r in rows),
            *(f"{x / 1e6:.3f}" for x in times),
            "-" if mode == "base" else f"{wins}/{len(cases)}",
        )


if __name__ == "__main__":
    logs = sorted(Path(sys.argv[1]).rglob("results.log"))
    if not logs:
        sys.exit("No results.log found")
    for log in logs:
        _report(log)
