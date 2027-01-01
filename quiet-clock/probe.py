"""Exercise quiet supervision via the installed wheel on three forwarded ports."""

from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from threading import Event, local
from time import monotonic, sleep
import json
import sys

from remote_agent import AgentTimeoutError, Client, StartRequest, new_request_id

sys.path.insert(0, str(Path("examples/workload").resolve()))
from supervision import supervise

worker = local()


def audit(event, args):
    """Count connection attempts during each wait without retaining addresses."""
    if event == "socket.connect" and getattr(worker, "active", None) is not None:
        worker.active["connections"] += 1


sys.addaudithook(audit)
keys = Path(sys.argv[1])
rates = {"stock": 1, "slow": 2, "fast": 0.5}


def client(rate, read):
    """Connect to the selected agent over mutual TLS."""
    port = 29481 + list(rates).index(rate)
    return Client(
        f"https://127.0.0.1:{port}",
        ca=keys / "ca.crt",
        cert=keys / "client.crt",
        key=keys / "client.key",
        read_timeout=read,
    )


def calibrate(rate):
    """Allow the runner deadline to fire without a competing controller stop."""
    with client(rate, 30) as c:
        req = StartRequest(
            request_id=new_request_id(),
            expected_instance_id=c.inspect().instance_id,
            argv=("/bin/sleep", "16"),
            timeout_seconds=2,
        )
        t = monotonic()
        pid = c.processes.start(req).id
        p = c.processes.wait(pid)
        elapsed = monotonic() - t
        assert p.outcome == "timed_out" and p.stop.reason == "timeout"
        assert 2 * rates[rate] <= elapsed < 2 * rates[rate] + 0.8
        assert c.processes.get(pid).cleanup == "confirmed"
        print(
            json.dumps(
                dict(
                    rate=rate,
                    case="calibration",
                    returned=round(elapsed, 4),
                    outcome=p.outcome,
                )
            ),
            flush=True,
        )


def trial(rate, case):
    """Give each invocation independent connection pools."""
    with client(rate, 30) as c, client(rate, 0.45) as short:
        return measure(rate, case, c, short)


def measure(rate, case, c, short):
    """Trace public operations around the unmodified workload supervisor."""
    budget = {"natural": 8, "tool": 6, "default": 32}.get(case, 4)
    duration = {"natural": "2.7", "default": "22"}.get(case, "16")
    argv = ("/bin/sleep", duration)
    rid = new_request_id()
    if case == "tool":
        argv = (
            "/tmp/quiet/tool" + rate,
            "exec",
            "--results",
            "/tmp/quiet/results",
            "--id",
            rid,
            "--mode",
            "timeout",
            "--limit-ms",
            "1000",
            "--",
            *argv,
        )
    request = StartRequest(
        request_id=rid,
        expected_instance_id=c.inspect().instance_id,
        argv=argv,
        timeout_seconds=budget,
        grace_seconds=1,
    )
    start, wait, stop = c.processes.start, c.processes.wait, c.processes.stop
    starts, stops, waits = [], [], []
    release = Event()

    def elapsed():
        return round(monotonic() - t, 4)

    def submit(req):
        starts.append(elapsed())
        p = start(req)
        ids.append(p.id)
        return p

    def interrupt(pid):
        assert ids == [pid]
        stops.append(elapsed())
        p = stop(pid)
        if case == "held":
            release.wait(10)
        return p

    def observe(pid):
        assert ids == [pid]
        event = {"begin": elapsed(), "connections": 0}
        worker.active = event
        waits.append(event)
        try:
            if case in ("retry", "held") and len(waits) <= 2:
                p = short.processes.wait(pid)
            elif case == "natural":
                p = wait(pid, timeout_seconds=1)
            else:
                p = wait(pid)
        except AgentTimeoutError:
            event.update(end=elapsed(), state="read_timeout")
            raise
        finally:
            worker.active = None
        event.update(end=elapsed(), state=p.state)
        if case == "held":
            release.wait(10)
        return p

    ids = []
    c.processes.start, c.processes.wait, c.processes.stop = submit, observe, interrupt
    t = monotonic()
    try:
        obs = supervise(c, request, reconciliation_seconds=2)
        returned = elapsed()
    finally:
        release.set()
    assert len(starts) == len(ids) == 1
    for _ in range(100):
        p = c.processes.get(ids[0], include_output=True)
        if p.cleanup == "confirmed":
            break
        sleep(0.02)
    assert p.request_id == rid and p.cleanup == "confirmed"
    assert p.stdout.size == p.stderr.size == 0, (p.stdout, p.stderr)
    reason = p.stop.reason if p.stop else None
    tool = None
    if case == "tool":
        with c.files.read("/tmp/quiet/results/" + rid + "/result.json") as stream:
            tool = json.loads(b"".join(stream))
        assert (
            tool.pop("id") == rid
            and tool["reason"] == "timeout"
            and tool["cleanup"] == "confirmed"
        )
    assert obs.process.id == ids[0]
    row = dict(
        rate=rate,
        case=case,
        budget=budget,
        starts=starts,
        stops=stops,
        waits=waits,
        returned=returned,
        expired=obs.deadline_expired,
        observed=obs.process.state,
        error=obs.error,
        outcome=p.outcome,
        code=p.exit_code,
        reason=reason,
        tool=tool,
        cleanup=p.cleanup,
        stdout=p.stdout.size,
        stderr=p.stderr.size,
    )
    print(json.dumps(row), flush=True)
    if case in ("retry", "held"):
        assert [w["state"] for w in waits[:2]] == ["read_timeout"] * 2
        assert waits[1]["connections"] == 1
        assert waits[2]["begin"] > 1.2
    if case in ("natural", "default", "tool"):
        assert (
            not stops
            and not obs.deadline_expired
            and p.outcome == "exited"
            and p.exit_code == 0
        )
        if case == "tool":
            assert rates[rate] <= returned < rates[rate] + 0.8
        else:
            assert waits[0]["state"] == "running"
            limit = 20 if case == "default" else rates[rate]
            assert limit - 0.01 <= waits[0]["end"] - waits[0]["begin"] < limit + 0.6
    elif rate == "fast":
        assert (
            not stops
            and not obs.deadline_expired
            and (p.outcome, reason) == ("timed_out", "timeout")
        )
        assert 2 <= returned < 3
    else:
        assert obs.deadline_expired and len(stops) == 1 and 4 <= stops[0] < 4.5
        if rate == "slow":
            assert (p.outcome, reason) == ("stopped", "client")
        if case == "held":
            assert 6 <= returned < 6.5 and obs.error and obs.process.state != "finished"
    if case != "held":
        assert obs.process.outcome == p.outcome and not obs.error


cases = [
    (rate, case) for rate in rates for case in ("natural", "tool", "plain", "retry")
]
cases.append(("slow", "held"))
with ThreadPoolExecutor(8) as pool:
    futures = [pool.submit(trial, "stock", "default")]
    futures.extend(pool.submit(calibrate, rate) for rate in rates)
    for _ in range(3):
        futures.extend(pool.submit(trial, *pair) for pair in cases)
    for f in futures:
        f.result()
