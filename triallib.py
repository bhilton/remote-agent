"""Start one disposable agent."""

import json
import subprocess
import sys
import time
from pathlib import Path
from remote_agent import Client

bin_dir = Path("trial").resolve()
creds = bin_dir / "credentials"


def wait(check):
    until = time.monotonic() + 90
    while time.monotonic() < until:
        if result := check():
            return result
        time.sleep(0.05)
    raise TimeoutError(check)


def connect(url):
    p = creds / "controller"
    return Client(
        url,
        ca=p / "agent-ca.crt",
        cert=p / "client.crt",
        key=p / "client.key",
        connect_timeout=3,
        read_timeout=6,
    )


def terminate(proc):
    if proc.poll() is None:
        proc.kill()
    proc.wait(5)


def launch(root, stack, age=0):
    cfg = root / "config.json"
    p = creds / "agent"
    cfg.write_text(
        json.dumps(
            {
                "listen": "127.0.0.1:0",
                "state_dir": "state",
                "tls": {
                    "certificate": str(p / "agent.crt"),
                    "private_key": str(p / "agent.key"),
                    "client_ca": str(p / "client-ca.crt"),
                },
                "processes": {
                    "max_age_seconds": age,
                    **(
                        {"containment": "process_group"}
                        if sys.platform == "linux"
                        else {}
                    ),
                },
            }
        )
    )
    server = subprocess.Popen(
        [bin_dir / "agent.exe", "serve", "--config", cfg], cwd=root
    )
    stack.callback(terminate, server)

    def address():
        assert server.poll() is None
        try:
            info = json.loads((root / "state/agent/listen.json").read_bytes())
        except FileNotFoundError, PermissionError:
            return
        if info["pid"] == server.pid:
            return "https://" + info["address"]

    url = wait(address)
    client = stack.enter_context(connect(url))
    info = client.inspect()
    return server, client, info, url
