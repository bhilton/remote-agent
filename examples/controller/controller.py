"""Run a command through the remote agent's authenticated HTTP API."""

import argparse
import base64
import json
import re
import ssl
import sys
import uuid
from http.client import IncompleteRead
from pathlib import Path
from urllib.parse import quote, urlsplit

from cryptography import x509
from cryptography.exceptions import UnsupportedAlgorithm
from urllib3 import HTTPSConnectionPool, Timeout
from urllib3.exceptions import (
    HTTPError,
    InvalidChunkLength,
    ProtocolError,
    ReadTimeoutError,
    SSLError,
)
from urllib3.response import BaseHTTPResponse

WAIT = "?wait=finished&timeout=60&include_output=true"
CERTIFICATE = re.compile(
    rb"-----BEGIN CERTIFICATE-----\s+[a-zA-Z0-9+/=\s]+-----END CERTIFICATE-----"
)


def _reject_password() -> str:
    # Without a callback OpenSSL prompts on the controlling terminal.
    raise ValueError("client key must be unencrypted")


def _tls(ca: Path, cert: Path, key: Path) -> ssl.SSLContext:
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = False
    # An explicitly trusted issuing CA can itself be an intermediate.
    context.verify_flags |= ssl.VERIFY_X509_PARTIAL_CHAIN
    try:
        bundle = ca.read_bytes()
        # Both PEM readers can skip unrelated text between valid blocks.
        blocks = CERTIFICATE.findall(bundle)
        if not blocks or CERTIFICATE.sub(b"", bundle).strip():
            raise ValueError("expected only PEM certificates")
        for block in blocks:
            certificate = x509.load_pem_x509_certificate(block)
            constraints = certificate.extensions.get_extension_for_class(
                x509.BasicConstraints
            )
            if not constraints.value.ca:
                raise ValueError("certificate is not a CA")
        context.load_verify_locations(cadata=b"\n".join(blocks).decode("ascii"))
    except (
        OSError,
        ValueError,
        x509.ExtensionNotFound,
        x509.DuplicateExtension,
        UnsupportedAlgorithm,
    ) as exc:
        raise ValueError(f"invalid CA bundle: {exc}") from exc
    context.load_cert_chain(cert, key, password=_reject_password)
    return context


def _connect(agent: str, ca: Path, cert: Path, key: Path) -> HTTPSConnectionPool:
    origin = urlsplit(agent)
    if (
        origin.scheme != "https"
        or not origin.hostname
        or origin.username is not None
        or origin.query
        or origin.fragment
        or origin.path not in ("", "/")
    ):
        raise ValueError("--agent requires an HTTPS origin")
    return HTTPSConnectionPool(
        origin.hostname,
        port=origin.port,
        ssl_context=_tls(ca, cert, key),
        assert_hostname=False,
        timeout=Timeout(connect=15, read=90),
    )


def _request(
    pool: HTTPSConnectionPool, path: str, body: bytes | None = None
) -> BaseHTTPResponse:
    is_start = body is not None
    response = pool.urlopen(
        "POST" if is_start else "GET",
        "/v1/processes" + path,
        body=body,
        headers={"Content-Type": "application/json"} if is_start else {},
        retries=False,
        redirect=False,
        preload_content=False,
    )
    if response.status == 200 or (is_start and response.status == 201):
        return response
    # Once the status is known, even a broken error body must not retry a start.
    with response:
        try:
            error = response.json()["error"]
            reason = f"{error['code']}: {error['message']}"
        except (HTTPError, OSError, ValueError, TypeError, KeyError) as exc:
            reason = f"invalid error response: {exc}"
        raise ValueError(f"HTTP {response.status}: {reason}")


def _process(
    pool: HTTPSConnectionPool, path: str, body: bytes | None = None
) -> dict[str, object]:
    with _request(pool, path + WAIT, body) as response:
        # Reading through http.client directly collapses invalid chunk lengths
        # and truncated chunks into the same IncompleteRead exception.
        process = json.loads(b"".join(response.stream()).decode("utf-8"))
    if not isinstance(process, dict):
        raise ValueError("expected a process object")
    return process


def _start(
    pool: HTTPSConnectionPool, request_id: str, argv: list[str]
) -> dict[str, object]:
    body = json.dumps(
        {
            "request_id": request_id,
            "argv": argv,
            "capture": {"stdout": "file", "stderr": "file"},
        }
    ).encode()
    try:
        return _process(pool, "", body)
    except (ProtocolError, ReadTimeoutError) as exc:
        # urllib3 wraps both broken connections and invalid HTTP in ProtocolError.
        # RemoteDisconnected is a ConnectionResetError as well as a BadStatusLine.
        # At EOF between chunks urllib3 reports only this message, with no
        # underlying exception. Other bare protocol errors may be malformed HTTP.
        if isinstance(exc, ProtocolError) and exc.args != (
            "Response ended prematurely",
        ):
            cause = exc.args[-1] if exc.args else None
            if isinstance(cause, InvalidChunkLength) or not isinstance(
                cause,
                (
                    ConnectionResetError,
                    ConnectionAbortedError,
                    BrokenPipeError,
                    IncompleteRead,
                ),
            ):
                raise
        return _process(pool, "", body)


def _output(
    pool: HTTPSConnectionPool, process: dict[str, object], path: str, results: Path
) -> None:
    # Preserve both inline prefixes even if the first continuation fails.
    continuations: dict[str, tuple[int, int]] = {}
    for name in ("stdout", "stderr"):
        stream = process.get(name)
        if not isinstance(stream, dict) or not isinstance(stream.get("data"), str):
            raise ValueError(f"missing {name} data")
        prefix = base64.b64decode(stream["data"], validate=True)
        size = stream.get("size")
        if (
            type(size) is not int
            or size < len(prefix)
            or stream.get("more") is not (size > len(prefix))
        ):
            raise ValueError(f"inconsistent {name} size")
        (results / name).write_bytes(prefix)
        if stream["more"]:
            continuations[name] = len(prefix), size
    for name, (offset, size) in continuations.items():
        with (
            _request(pool, f"{path}/{name}?offset={offset}") as response,
            (results / name).open("ab") as file,
        ):
            length = response.headers.get("Content-Length", "")
            written = 0
            # Decoding buffers a short read until the next read, losing those
            # bytes if the connection breaks before the chunk fills.
            for chunk in response.stream(65536, decode_content=False):
                written += file.write(chunk)
            # Keep all delivered bytes, even if the framing is wrong. A surviving
            # child may have appended more since the snapshot.
            if not length.isascii() or not length.isdecimal() or written != int(length):
                raise ValueError(f"invalid {name} content length")
            if offset + written < size:
                raise ValueError(f"{name} shorter than snapshot")


def _summary(process: dict[str, object]) -> dict[str, object]:
    if not isinstance(process.get("outcome"), str) or not process["outcome"]:
        raise ValueError("missing outcome")
    if (process["outcome"] == "exited" or "exit_code" in process) and type(
        process.get("exit_code")
    ) is not int:
        raise ValueError("invalid exit code")
    fields = ("request_id", "id", "outcome", "exit_code", "detail", "interrupt_reason")
    return {name: process[name] for name in fields if name in process}


def main(argv: list[str]) -> int:
    """Return a local status and print the remote outcome as JSON."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--agent", required=True)
    for name in ("ca", "cert", "key", "results"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("command", nargs="+")
    args = parser.parse_args(argv)
    request_id = str(uuid.uuid4())
    diagnostic = f"request_id={request_id}"
    try:
        with _connect(args.agent, args.ca, args.cert, args.key) as pool:
            args.results.mkdir()
            process = _start(pool, request_id, args.command)
            pid = process.get("id")
            if not isinstance(pid, str) or not pid or pid in (".", ".."):
                raise ValueError("invalid process ID")
            diagnostic += f" id={pid}"
            path = "/" + quote(pid, safe="")
            while True:
                if process.get("request_id") != request_id or process.get("id") != pid:
                    raise ValueError("inconsistent process identity")
                if process.get("state") == "finished":
                    break
                if process.get("state") not in ("accepted", "running"):
                    raise ValueError("invalid process state")
                process = _process(pool, path)
            summary = _summary(process)
            diagnostic += " incomplete output"
            _output(pool, process, path, args.results)
    except KeyboardInterrupt:
        print(f"{diagnostic}: cancelled", file=sys.stderr)
        return 130
    except (SSLError, ssl.SSLError) as exc:
        print(f"{diagnostic}: TLS failure: {exc}", file=sys.stderr)
        return 2
    except (ValueError, OSError, HTTPError) as exc:
        print(f"{diagnostic}: {exc}", file=sys.stderr)
        return 2
    print(json.dumps(summary))
    return 0 if summary["outcome"] == "exited" and summary["exit_code"] == 0 else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
