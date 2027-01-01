"""Cut active TLS connections without inspecting records or terminating TLS."""

import socket
from contextlib import contextmanager, suppress
from socketserver import BaseRequestHandler, ThreadingTCPServer
from threading import Lock, Thread
from urllib.parse import urlsplit


def shutdown(sock):
    with suppress(OSError):
        sock.shutdown(socket.SHUT_RDWR)


def copy(src, dst):
    with suppress(OSError):
        while data := src.recv(65536):
            dst.sendall(data)
    shutdown(dst)


@contextmanager
def relay(url):
    """Only the two initial follow requests use this relay before the cut."""
    target = urlsplit(url)
    lock = Lock()
    active = set()
    opened = []

    class Bridge(BaseRequestHandler):
        def handle(self):
            with socket.create_connection((target.hostname, target.port)) as upstream:
                pair = self.request, upstream
                with lock:
                    active.add(pair)
                    opened.append(True)
                thread = Thread(target=copy, args=pair, daemon=True)
                thread.start()
                copy(upstream, self.request)
                thread.join(3)
                with lock:
                    active.remove(pair)

    def cut():
        with lock:
            assert len(active) == len(opened) == 2
            for pair in active:
                for sock in pair:
                    shutdown(sock)

    with ThreadingTCPServer(("127.0.0.1", 0), Bridge) as server:
        Thread(target=server.serve_forever, daemon=True).start()
        try:
            yield f"https://127.0.0.1:{server.server_address[1]}", cut, opened
        finally:
            server.shutdown()
