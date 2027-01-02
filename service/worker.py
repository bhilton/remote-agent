"""Serve as the host client or a bounded read-only recovery helper."""

import json
import os
from pathlib import Path
import socket
import sys
from time import monotonic, sleep

from remote_agent import AgentError, Client, StartRequest, new_request_id


def query(port, identity, op="probe"):
    """Require a fresh challenge response bound to this invocation."""
    end = monotonic() + 8
    while True:
        token = new_request_id()
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=2) as s:
                s.sendall(json.dumps([token, op]).encode() + b"\n")
                s.shutdown(socket.SHUT_WR)
                with s.makefile("rb") as stream:
                    line = stream.readline(256)
            if line:
                owner, echo, state = json.loads(line)
                assert echo == token
                return state if owner == identity else "wrong_identity"
        except ConnectionRefusedError, ConnectionResetError:
            pass
        # VM forwarding may trail publication of the guest port.
        if monotonic() >= end:
            raise TimeoutError("loopback")
        sleep(0.05)


def port(c, root, name):
    """Read an atomically published port, which alone grants no readiness."""
    end = monotonic() + 6
    while monotonic() < end:
        try:
            with c.files.read(root + "/" + name + ".port") as src:
                return int(b"".join(src))
        except AgentError as exc:
            if exc.code != "file_not_found":
                raise
        sleep(0.04)
    raise TimeoutError(name)


def run(c, req, case, note):
    """Submit once, then exit abruptly at the requested handoff boundary."""
    p = c.processes.start(req)
    assert p.state in ("accepted", "running", "finished")
    if case == "no_id":
        os._exit(71)
    note.write_text(p.id)
    if case == "early":
        final = c.processes.wait(p.id, timeout_seconds=5)
        assert final.outcome == "exited" and final.exit_code == 23
        return
    addr = port(c, req.cwd, "target")
    assert query(addr, req.request_id) == "warming"
    if case == "warming":
        os._exit(72)
    c.files.write(req.cwd + "/enable", b"")
    assert query(addr, req.request_id) == "ready"
    if case == "stall":
        c.files.write(req.cwd + "/stall", b"")
        os._exit(74)
    if case == "ready":
        os._exit(73)
    assert case == "normal"
    c.files.write(req.cwd + "/target.finish", b"")


def lookup(c, req, known):
    """Find one matching process using only public reads."""
    if known:
        p = c.processes.get(known)
        return p.id if p.request_id == req.request_id and p.argv == req.argv else None
    found = []
    after = None
    while True:
        page = c.processes.list(after=after, limit=2)
        found.extend(p for p in page.processes if p.request_id == req.request_id)
        after = page.next
        if after is None:
            break
    if (
        len(found) == 1
        and found[0].argv == req.argv
        and found[0].timeout_seconds == req.timeout_seconds
    ):
        return found[0].id
    return None


if __name__ == "__main__":
    inputs = json.load(sys.stdin)
    request = StartRequest(**inputs["request"])
    for key in ("ca", "cert", "key"):
        inputs["connection"][key] = Path(inputs["connection"][key])
    with Client(**inputs["connection"]) as client:
        if inputs["mode"] == "submit":
            run(client, request, inputs["case"], Path(inputs["note"]))
        else:
            print(json.dumps(lookup(client, request, inputs["known"])))
