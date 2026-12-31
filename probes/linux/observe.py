"""Check nested cleanup with a real agent and an outside pidfd observer."""

import contextlib
import json
import os
import select
import signal
import subprocess
import tempfile
import time
import urllib.request
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROLES = ["executor", "runner", "ownerA", "toolA", "childA", "ownerB", "toolB", "childB"]


def wait(test, message):
    """Bound every observation independently of agent behavior."""
    end = time.monotonic() + 8
    while time.monotonic() < end:
        result = test()
        if result:
            return result
        time.sleep(0.02)
    raise TimeoutError(message)


def group(pid):
    """Read actual group membership independently of the fixture."""
    path = Path(f"/proc/{pid}/cgroup").read_text().strip()
    assert path.startswith("0::/"), path
    return Path("/sys/fs/cgroup") / path[4:]


def run(mode, failure, root, stack):
    """Execute one fault sequence while an unrelated command stays live."""
    config = root / "config"
    config.write_text(
        json.dumps(
            {
                "listen": "127.0.0.1:0",
                "state_dir": str(root / "state"),
                "processes": {"containment": mode},
            }
        )
    )
    agent = stack.enter_context(
        subprocess.Popen([HERE / "agent", "serve", "--dev", "--config", config])
    )
    stack.callback(agent.terminate)
    listen = root / "state/agent/listen.json"
    wait(listen.exists, "starting agent")
    url = "http://" + json.loads(listen.read_text())["address"] + "/v1/"

    def api(path, body=None):
        request = urllib.request.Request(
            url + path,
            data=json.dumps(body).encode() if body is not None else None,
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(request, timeout=3) as response:
            return json.load(response)

    info = api("agent")
    assert (
        info["process_containment"] == mode and info["process_containment_available"]
    ), info

    def start(role):
        record = api(
            "processes",
            {
                "argv": [str(HERE / "fixture"), role, str(root), mode],
                "expected_instance_id": info["instance_id"],
                "request_id": str(uuid.uuid4()),
                "timeout_seconds": 35,
                "grace_seconds": 0,
            },
        )
        return "processes/" + record["id"]

    independent = start("independent")
    tracked = start("executor")
    pids, fds = {}, {}
    for role in [*ROLES, "independent"]:
        marker = root / role
        wait(marker.exists, role)
        pids[role] = int(marker.read_text())
        fd = os.pidfd_open(pids[role])
        fds[role] = fd
        stack.callback(os.close, fd)
        expected = "agent" if role == "runner" else "fixture"
        assert Path(f"/proc/{pids[role]}/exe").samefile(HERE / expected)

    def kill(role):
        signal.pidfd_send_signal(fds[role], signal.SIGKILL)

    def gone(*roles):
        for role in roles:
            assert select.select([fds[role]], [], [], 8)[0], role + " still alive"

    def ping(*roles):
        for role in roles:
            pong = root / (role + ".pong")
            token = uuid.uuid4().hex
            (root / (role + ".ping")).write_text(token)
            wait(
                lambda pong=pong, token=token: (
                    pong.exists() and pong.read_text() == token
                ),
                role + " did not answer",
            )

    outer = group(pids["executor"])
    if mode == "cgroup":
        assert outer.name == "command-" + tracked.split("/")[-1]
        assert group(pids["independent"]) != outer
    for op in "AB":
        assert group(pids["owner" + op]) == outer
        for prefix in ["tool", "child"]:
            assert group(pids[prefix + op]) == (
                outer / op if mode == "cgroup" else outer
            )
        assert os.getsid(pids["child" + op]) == pids["child" + op]
        assert os.getpgid(pids["tool" + op]) == pids["tool" + op]

    kill("ownerA")
    gone("ownerA")
    ping("toolA", "childA")
    if mode == "cgroup":
        (outer / "A/cgroup.kill").write_text("1")
        wait(
            lambda: "populated 0" in (outer / "A/cgroup.events").read_text(),
            "A populated",
        )
    else:
        os.killpg(pids["toolA"], signal.SIGKILL)
        gone("toolA")
        ping("childA")
        kill("childA")
    gone("toolA", "childA")
    ping("ownerB", "toolB", "childB", "executor")
    kill(failure)
    gone(failure)
    history = []

    def finished():
        record = api(tracked)
        if record["state"] == "finished":
            history.append(record.get("cleanup"))
            if mode == "process_group" or history[-1] == "confirmed":
                return record

    record = wait(finished, "command final outcome and cleanup")
    if failure == "runner":
        assert (
            record["outcome"] == "interrupted"
            and record["interrupt_reason"] == "runner_lost"
        )
    else:
        assert record["outcome"] == "exited" and record["exit_code"] == 137, record
    if mode == "cgroup":
        # Confirmation must already cover B. Waiting here could mask early success.
        for role in ["ownerB", "toolB", "childB"]:
            assert select.select([fds[role]], [], [], 0)[0], (
                role + " alive at confirmation"
            )
    else:
        assert "cleanup" not in record
        ping("toolB", "childB")
        kill("toolB")
        kill("childB")
    gone(*ROLES)
    ping("independent")
    api(independent + "/stop", {})
    gone("independent")
    wait(lambda: api(independent)["state"] == "finished", "independent stop")
    wait(lambda: api("agent")["process_cleanup_ready"], "cleanup readiness")
    print(
        mode,
        failure,
        "A survived owner loss; B isolated;",
        record["outcome"],
        "first/final cleanup",
        history[0],
        history[-1],
        "B",
        "escaped" if mode == "process_group" else "gone",
        "independent responsive",
        flush=True,
    )


if __name__ == "__main__":
    if not __debug__ or os.getuid() == 0:
        raise SystemExit("Require an ordinary user and enabled assertions")
    for mode, failure in [
        ("cgroup", "executor"),
        ("cgroup", "runner"),
        ("process_group", "executor"),
    ]:
        with tempfile.TemporaryDirectory() as path, contextlib.ExitStack() as stack:
            run(mode, failure, Path(path), stack)
