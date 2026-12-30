"""Observe which TLS operation surfaces a loopback client certificate refusal."""

import socket
import ssl
import sys
import time
from collections import Counter
from pathlib import Path

from remote_agent._tls import tls_context


def trial(context: ssl.SSLContext, address: str, mode: str) -> tuple:
    """Use a fresh connection and record the first observed failure."""
    host, port = address.rsplit(":", 1)
    headers = (
        f"POST /v1/processes HTTP/1.1\r\nHost: {address}\r\n"
        "Content-Type: application/json\r\nContent-Length: 2\r\n\r\n"
    ).encode("ascii")
    version = None
    with socket.create_connection((host, int(port)), timeout=3) as raw:
        raw.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        phase = "handshake"
        try:
            with context.wrap_socket(raw, server_hostname=host) as stream:
                version = stream.version()
                if mode != "read-first":
                    if mode == "delayed":
                        time.sleep(0.010)
                    phase = "headers"
                    stream.sendall(headers)
                    phase = "body"
                    stream.sendall(b"{}")
                phase = "read"
                if stream.recv(1):
                    raise AssertionError("untrusted client received application data")
                return version, phase, "EOF"
        except TimeoutError:
            raise
        except OSError as exc:
            return (
                version,
                phase,
                type(exc).__name__,
                getattr(exc, "winerror", None),
                getattr(exc, "reason", None),
            )


if __name__ == "__main__":
    address, directory, mode = sys.argv[1:]
    root = Path(directory)
    context = tls_context(root / "agent-ca.crt", root / "client.crt", root / "client.key")
    if mode == "tls12":
        context.maximum_version = ssl.TLSVersion.TLSv1_2
    print(sys.version, ssl.OPENSSL_VERSION, mode)
    print(Counter(trial(context, address, mode) for _ in range(100)))
