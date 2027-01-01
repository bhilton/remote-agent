"""Exercise recovery over mutual TLS against a disposable agent."""

import faulthandler
import json
import subprocess
import sys
from contextlib import ExitStack
from pathlib import Path
from time import monotonic

from examples.controller.evidence import Logs
from relay import relay
from triallib import bin_dir, connect, launch, wait

from remote_agent import (
    LogData,
    LogError,
    LogFound,
    LogLost,
    LogRotated,
    OutputData,
    StartRequest,
    TransientTransportError,
    new_request_id,
)

sample = Path(__file__).resolve().parent / "examples/workload"
sys.path.insert(0, str(sample))
from callbacks import Delivery
from framework import Workload, decode
from observer import Observer

raw = (sample / "testdata/success.jsonl").read_bytes()
lines = raw.splitlines(keepends=True)
prefix = b"".join(lines[:4]) + lines[4][:24]
middle = b"".join(lines[:5]) + lines[5][:12]
partial = b"old: \xe2"
tail = b"\x82\xac\n"
new = b"new: independent\n"
head = b"prefix\n"
output = head + bytes(range(256)) * 8192


def archive(root, lost):
    return (root / "elsewhere" if lost else root) / "old.txt"


def fixture(root, lost, count):
    """Produce stable checkpoints and make the tail conditional on plugin success."""
    (root / "elsewhere").mkdir()
    (root / "ops").mkdir()
    events = root / "events"
    log = root / "app.log"
    events.write_bytes(prefix)
    log.write_bytes(partial)
    sys.stdout.buffer.write(head)
    sys.stdout.buffer.flush()
    wait((root / "cut").exists)
    with log.open("ab") as f:
        f.write(tail)
    log.rename(archive(root, lost))
    log.write_bytes(new)
    (root / "many").mkdir()
    for i in range(count):
        (root / "many" / f"{i:03}.log").write_bytes(f"item {i}\n".encode())
    with events.open("ab") as f:
        f.write(middle[len(prefix) :])
    (root / "ready").touch()
    subprocess.run(
        [
            sys.executable,
            "-I",
            sample / "reference/plugin.py",
            bin_dir / "workload.exe",
            root / "ops",
            "60000",
        ],
        stdout=sys.stderr,
        check=True,
        timeout=40,
    )
    wait((root / "finish").exists)
    sys.stdout.buffer.write(output[len(head) :])
    with events.open("ab") as f:
        f.write(raw[len(middle) :])


def read_files(client, pattern):
    """Read stable files without carrying forward any prior cursor."""
    result = {}
    with client.logs.collect([str(pattern)]) as stream:
        for batch in stream:
            for e in batch.events:
                if isinstance(e, LogFound):
                    assert e.offset == 0 and e.path not in result
                    result[e.path] = bytearray()
                else:
                    assert isinstance(e, LogData) and len(result[e.path]) == e.offset, e
                    result[e.path].extend(e.data)
    return result


def faults(root, after, calls):
    def callback(event):
        calls.append(event.sequence)
        if event.sequence == 4:
            if after:
                (root / f"effect{after}").write_bytes(b"once")
            raise RuntimeError("ambiguous")

    return Delivery(callback)


def take(observer, expected, saved, deadline):
    while observer.offset < len(expected):
        assert observer.receive(deadline), observer.live_error
    assert saved.read_bytes() == expected


def initial(stream, logs):
    data = b""
    logs.begin()
    for batch in stream:
        logs.commit(batch)
        for e in batch.events:
            if isinstance(e, LogData):
                assert e.offset == len(data)
                data += e.data
            else:
                assert isinstance(e, LogFound) and e.offset == 0
        if data == partial:
            return data
    raise AssertionError


def rotation(client, logs, path, lost, retained):
    """A resumed response can announce both identities under the original name."""
    logs.begin()
    parts = {}
    markers = []
    starts = {}
    with client.logs.collect([str(path)], cursor=logs.cursor) as stream:
        for batch in stream:
            logs.commit(batch)
            for e in batch.events:
                if isinstance(e, LogFound):
                    assert e.path == str(path) and e.file not in parts
                    assert e.offset in (0, len(retained)) and e.offset not in starts
                    starts[e.offset] = e.file
                    parts[e.file] = retained if e.offset else b""
                elif isinstance(e, LogData):
                    assert e.offset == len(parts[e.file])
                    parts[e.file] += e.data
                else:
                    markers.append(e)
    assert logs.complete == (not lost)
    assert parts[starts[0]] == new
    if lost:
        assert markers == [LogLost(str(path), len(partial))]
        assert len(parts) == 1
        return retained
    old = starts[len(retained)]
    assert parts[old] == partial + tail
    assert markers == [LogRotated(old, len(partial + tail))]
    return parts[old]


def capacity(client, root, count):
    directory = root / "capacity"
    directory.mkdir()
    logs = Logs(directory)
    logs.begin()
    seen = {}
    errors = []
    with client.logs.follow(
        [str(root / "many" / "*.log")], heartbeat_seconds=1
    ) as stream:
        for index, batch in enumerate(stream):
            logs.commit(batch)
            for e in batch.events:
                if isinstance(e, LogError):
                    assert (
                        index == 0
                        and e.path is None
                        and e.file is None
                        and "limit of 256" in e.message
                    )
                    errors.append(e)
                elif isinstance(e, LogData):
                    assert e.offset == len(seen[e.path])
                    seen[e.path] += e.data
                else:
                    assert (
                        isinstance(e, LogFound) and e.offset == 0 and e.path not in seen
                    )
                    seen[e.path] = b""
            if len(seen) == 256 and not batch.events:
                break
    assert len(errors) == count - 256 and logs.complete == (count == 256)
    return seen, logs


def trial(client, info, url, index):
    lost = bool(index & 1)
    count = 256 + index // 2
    root = bin_dir / str(index)
    root.mkdir()
    saved = root / "saved"
    log = root / "app.log"
    logs = Logs(root)
    work = Workload("fixture", 3, 10)
    req = StartRequest(
        request_id=new_request_id(),
        expected_instance_id=info.instance_id,
        argv=(
            sys.executable,
            str(Path(__file__).resolve()),
            str(root),
            str(int(lost)),
            str(count),
        ),
        timeout_seconds=60,
        grace_seconds=0,
    )
    p = client.processes.start(req)
    calls = [[], []]
    deliveries = [faults(root, i, calls[i]) for i in range(2)]

    def offer(event):
        for d in deliveries:
            d.offer(event)

    try:
        with (
            relay(url) as (via, cut, opened),
            connect(via) as reader,
            Observer(reader, work, root / "events", saved, offer=offer) as obs,
        ):
            deadline = monotonic() + 45
            obs.follow(deadline)
            take(obs, prefix, saved, deadline)
            assert [e.sequence for e in obs.events] == [1, 2, 3, 4]
            with reader.logs.follow([str(log)], heartbeat_seconds=1) as stream:
                retained = initial(stream, logs)
                cut()
                try:
                    for b in stream:
                        assert not b.events
                except TransientTransportError:
                    pass
                else:
                    raise AssertionError("no transport failure")
            (root / "cut").touch()
            wait((root / "ready").exists)
            take(obs, middle, saved, deadline)
            assert len(opened) >= 3 and len(obs.events) == 5
            obs.stop()
            old = rotation(client, logs, log, lost, retained)
            seen, coverage = capacity(client, root, count)
            with client.processes.follow_stdout(p.id, heartbeat_seconds=1) as stream:
                live = b""
                for item in stream:
                    if isinstance(item, OutputData):
                        assert item.offset == len(live)
                        live += item.data
                    if live == head:
                        break
            assert client.processes.get(p.id).state == "running"
            (root / "finish").touch()
            final = client.processes.wait(p.id, timeout_seconds=15)
            if final.exit_code != 0:
                with client.processes.stderr(p.id) as errors:
                    print(b"".join(errors)[-2000:], flush=True)
            assert (
                final.request_id == req.request_id
                and final.state == "finished"
                and final.outcome == "exited"
                and final.exit_code == 0
                and not final.stop
            )
            assert obs.drain(deadline) and obs.live_error is None
            assert [e.sequence for e in obs.events] == list(range(1, 9))
            assert [e.phase for e in obs.events] == ["live"] * 5 + ["final"] * 3
            assert [e.payload for e in obs.events] == list(
                decode([raw], work.attempt_id)
            )
    finally:
        results = [d.finish() for d in deliveries]
    assert (
        results[0] == results[1]
        and not results[0].complete
        and results[0].last_delivered_sequence == 3
    )
    assert calls == [[1, 2, 3, 4]] * 2 and (root / "effect1").read_bytes() == b"once"
    assert not (root / "effect0").exists()
    assert (
        saved.read_bytes()
        == raw
        == read_files(client, root / "events")[str(root / "events")]
    )
    prior = archive(root, lost)
    original = read_files(client, prior)[str(prior)]
    assert original == partial + tail and original.startswith(old)
    assert read_files(client, log)[str(log)] == new
    with client.processes.stdout(p.id, offset=len(live)) as stream:
        resumed = live + b"".join(stream)
    with client.processes.stdout(p.id) as stream:
        assert resumed == b"".join(stream) == output
    all_files = {}
    for i in range(3):
        all_files.update(read_files(client, root / "many" / f"{i}*.log"))
    assert all_files == {
        str(root / "many" / f"{i:03}.log"): f"item {i}\n".encode() for i in range(count)
    }
    assert all(all_files[k] == v for k, v in seen.items())
    assert logs.complete == (not lost) and coverage.complete == (count == 256)
    row = dict(
        index=index,
        connections=len(opened),
        events=[len(prefix), len(middle), len(raw)],
        effects=[int((root / f"effect{i}").exists()) for i in range(2)],
        callback=results[0].last_delivered_sequence,
        attempts=calls,
        old=[len(old), len(original)],
        lost=lost,
        missing=[Path(k).name for k in all_files.keys() - seen.keys()],
        live_files=len(seen),
        final_files=len(all_files),
        warning=not coverage.complete,
        stdout=[len(live), len(resumed)],
        containment=info.process_containment,
    )
    print(row, flush=True)
    with (bin_dir / "rows.jsonl").open("a") as file:
        print(json.dumps(row), file=file)


if __name__ == "__main__":
    if len(sys.argv) > 1:
        fixture(Path(sys.argv[1]), bool(int(sys.argv[2])), int(sys.argv[3]))
    else:
        with ExitStack() as stack:
            info, url = launch(bin_dir, stack)
            with connect(url) as client:
                for index in range(4):
                    faulthandler.dump_traceback_later(75, exit=True)
                    trial(client, info, url, index)
