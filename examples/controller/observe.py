"""Temporary Windows timing and HTTP error controls for one submission."""
import io
import os
import runpy
import ssl
import sys
import time
from unittest.mock import patch
from urllib3 import HTTPSConnectionPool, HTTPResponse

sendall = ssl.SSLSocket.sendall

def observe(self, data, *args, **kwargs):
    header = data.startswith(b"POST ")
    if header:
        time.sleep(0.010)
    try:
        return sendall(self, data, *args, **kwargs)
    except OSError as exc:
        print("WRITE", "headers" if header else "body", exc.errno, file=sys.stderr)
        raise

if os.environ["AUTH_CONTROL"] == "http":
    reply = HTTPResponse(body=io.BytesIO(b'{"error":{"code":"internal","message":"injected"}}'),status=500,preload_content=False)
    with patch.object(HTTPSConnectionPool, "urlopen", side_effect=[ConnectionResetError("lost"), reply]):
        runpy.run_path("controller.py", run_name="__main__")
else:
    ssl.SSLSocket.sendall = observe
    runpy.run_path("controller.py", run_name="__main__")
