"""Check operations from outside a standalone attempt or agent command."""

import contextlib
import json
import os
import select
import signal
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

here = Path(__file__).resolve().parent


def wait(test, label):
    """Bound every observer wait."""
    until = time.monotonic() + 9
    while time.monotonic() < until:
        if result := test():
            return result
        time.sleep(0.005)
    raise TimeoutError(label)


def group(pid):
    """Read the process's actual cgroup."""
    p = Path(f"/proc/{pid}/cgroup").read_text().strip()
    assert p.startswith("0::/")
    return Path("/sys/fs/cgroup") / p[4:]


def trial(root, stack, mode, remote):
    """Verify signal reach, identities and drain before allowing another operation."""

    def read(name):
        return wait(lambda: (root / name).exists() and (root / name).read_text(), name)

    def touch(name):
        (root / name).touch()

    def gate(name):
        wait((root / name).exists, name)

    def api(path, body=None):
        req = urllib.request.Request(
            url + path,
            data=json.dumps(body).encode() if body is not None else None,
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=3) as resp:
            return json.load(resp)

    argv = [str(here / "probe"), str(root), mode, "run"]
    prep = [*argv[:-1], "prepare"]
    if remote:
        config = root / "config"
        config.write_text(
            json.dumps(
                dict(
                    listen="127.0.0.1:0",
                    state_dir=str(root / "state"),
                    processes=dict(containment="cgroup"),
                )
            )
        )
        agent = stack.enter_context(
            subprocess.Popen([here / "agent", "serve", "--dev", "--config", config])
        )
        stack.callback(agent.terminate)
        url = (
            "http://" + json.loads(read("state/agent/listen.json"))["address"] + "/v1/"
        )
        info = api("agent")
        assert (
            info["process_containment"] == "cgroup"
            and info["process_containment_available"]
        )
        before = api(
            "processes",
            dict(
                expected_instance_id=info["instance_id"],
                request_id="prepare",
                timeout_seconds=15,
                grace_seconds=0,
                argv=prep,
            ),
        )

        def prepared():
            record = api("processes/" + before["id"])
            if record.get("cleanup") == "confirmed":
                return record

        done = wait(prepared, "prepare cleanup")
        assert done["outcome"] == "exited" and done["exit_code"] == 0
        prior = Path(read("prepared"))
        assert prior.name == "command-" + before["id"] and not prior.exists()
        proc = api(
            "processes",
            dict(
                expected_instance_id=info["instance_id"],
                request_id="trial",
                timeout_seconds=22,
                grace_seconds=0,
                argv=argv,
            ),
        )
        path = "processes/" + proc["id"]
    else:
        subprocess.run(prep, check=True, timeout=10)
        run = stack.enter_context(subprocess.Popen(argv))
        stack.callback(run.terminate)
    pids = {}
    fds = {}

    def pin(role):
        pid = int(read(role))
        pids[role] = pid
        fd = os.pidfd_open(pid)
        fds[role] = fd
        stack.callback(os.close, fd)
        assert not gone(role)
        return pid

    def gone(role):
        return bool(select.select([fds[role]], [], [], 0)[0])

    def kill(role):
        signal.pidfd_send_signal(fds[role], signal.SIGKILL)
        wait(lambda: gone(role), role + " survived")

    def ping(role, i):
        touch(role + ".ping" + str(i))
        gate(role + ".pong" + str(i))
        assert not gone(role)

    base = group(pin("run"))
    if remote:
        assert base != prior
        assert base.name == "command-" + proc["id"]
    attempt = base / ("trial-" + str(pids["run"]))
    assert group(pin("plugin")) == attempt
    for op in ("B", "A"):
        if mode == "stale" and op == "A":
            continue
        assert group(pin("exec" + op)) == attempt
        for prefix in ("tool", "child"):
            assert group(pin(prefix + op)) == attempt / op
        assert os.getsid(pids["child" + op]) == pids["child" + op]
    result = dict(mode=mode, remote=remote)
    if mode == "outer":
        api(path + "/stop", {})
    elif mode == "plugin":
        kill("plugin")
    else:
        ping("childB", 1)
        if mode in ("abort", "recover"):
            kill("execA")
            assert int(read("fault")) == -9
            ping("toolA", 1)
            ping("childA", 1)
            result["orphan_alive"] = True
            touch("ack")
        elif mode == "stale":
            assert int(read("fault")) == 18 and not (root / "toolA").exists()
            result["placement"] = read("status")
            touch("ack")
        else:
            touch("arm")
            if mode == "fork":
                assert group(pin("late")) == attempt / "A"
            reason, code, force, ms = read("status").split()
            result.update(reason=reason, code=int(code), force=force, ms=int(ms))
            assert (reason, int(code)) == (
                ("early", 0) if mode == "early" else ("duration", 21)
            )
            assert force == ("false" if mode == "cooperate" else "true")
            assert (int(ms) < 350) == (mode == "early")
            assert (root / "childA.term").exists()
        if mode not in ("abort", "stale"):
            gate("proposed")
            assert not (attempt / "A").exists()
            assert all(gone(r) for r in fds if r.endswith("A") or r == "late")
            assert not (root / "toolC").exists()
            for role in ("toolB", "childB"):
                ping(role, 2)
                assert not (root / (role + ".term")).exists()
            touch("allow")
            gate("Cdone")
            assert not (attempt / "C").exists() and not gone("execB")
            touch("finish")
    aborted = mode in ("plugin", "abort", "stale")
    if mode != "outer":
        assert read("closed") == str(aborted).lower()
    if remote:

        def terminal():
            record = api(path)
            if record.get("cleanup") == "confirmed":
                return record

        final = wait(terminal, "remote cleanup")
        if mode == "outer":
            assert final["outcome"] == "stopped"
        else:
            assert final["outcome"] == "exited" and final["exit_code"] == (
                17 if aborted else 0
            ), final
        result["outer"] = final["outcome"]
    else:
        assert run.wait(5) == (17 if aborted else 0)
    assert all(gone(r) for r in fds), [r for r in fds if not gone(r)]
    assert not attempt.exists()
    if aborted or mode == "outer":
        assert not (root / "toolC").exists()
    result["continued"] = (root / "Cdone").exists()
    print(json.dumps(result), flush=True)


if __name__ == "__main__":
    if not __debug__ or not os.getuid():
        raise SystemExit("ordinary user and assertions required")
    for remote in (False, True):
        for mode in [
            "cooperate",
            "resist",
            "early",
            "fork",
            "recover",
            "abort",
            "stale",
            "plugin",
        ] + (["outer"] if remote else []):
            with tempfile.TemporaryDirectory() as d, contextlib.ExitStack() as stack:
                print("testing", remote, mode, file=sys.stderr, flush=True)
                trial(Path(d), stack, mode, remote)
