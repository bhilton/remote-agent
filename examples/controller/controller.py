"""Run a command through the remote agent's authenticated HTTP API."""

import argparse
import base64
import json
import math
import re
import ssl
import sys
import uuid
from pathlib import Path
from urllib.parse import quote, urlsplit

from cryptography import x509
from cryptography.exceptions import UnsupportedAlgorithm
from urllib3 import HTTPSConnectionPool, Timeout
from urllib3.exceptions import (
    HTTPError,
    SSLError,
)

import live
import processes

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


def _connect(
    agent: str, ca: Path, cert: Path, key: Path, connect: float, read: float
) -> HTTPSConnectionPool:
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
        timeout=Timeout(
            connect=connect,
            read=read,
        ),
    )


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
            processes.request(pool, f"{path}/{name}?offset={offset}") as response,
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


def main(argv: list[str]) -> int:
    """Return a local status and print the remote outcome as JSON."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--agent", required=True)
    for name in ("ca", "cert", "key", "results"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--live", action="store_true")
    parser.add_argument("--log", action="append", default=[])
    parser.add_argument("--heartbeat-seconds", type=int, default=5)
    parser.add_argument("--stream-timeout", type=float, default=15)
    parser.add_argument("--connect-timeout", type=float, default=15)
    parser.add_argument("--read-timeout", type=float, default=90)
    parser.add_argument("--log-drain-timeout", type=float, default=30)
    parser.add_argument("--recovery-timeout", type=float, default=0)
    parser.add_argument("command", nargs="+")
    args = parser.parse_args(argv)
    for name, value in vars(args).items():
        if name.endswith("_timeout") and (
            not math.isfinite(value)
            or value < 0
            or (not value and name != "recovery_timeout")
        ):
            parser.error(f"invalid --{name.replace('_', '-')}")
    if not 1 <= args.heartbeat_seconds <= 300:
        parser.error("--heartbeat-seconds must be between 1 and 300")
    if args.stream_timeout <= args.heartbeat_seconds:
        parser.error("--stream-timeout must exceed --heartbeat-seconds")
    if args.read_timeout <= 60:
        parser.error("--read-timeout must exceed 60")
    request_id = str(uuid.uuid4())
    diagnostic = f"request_id={request_id}"
    try:
        with _connect(
            args.agent,
            args.ca,
            args.cert,
            args.key,
            args.connect_timeout,
            args.read_timeout,
        ) as pool:
            args.results.mkdir()
            if args.live or args.log:
                summary = live.collect(pool, args, request_id)
            else:
                process = processes.start(pool, request_id, args.command)
                pid = processes.identity(process, request_id, "")
                diagnostic += f" id={pid}"
                path = "/" + quote(pid, safe="")
                while process["state"] != "finished":
                    process = processes.process(pool, path + processes.WAIT_WITH_OUTPUT)
                    processes.identity(process, request_id, pid)
                summary = processes.summary(process)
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
    if any(not value for key, value in summary.items() if key.endswith("_complete")):
        return 2
    return 0 if summary["outcome"] == "exited" and summary["exit_code"] == 0 else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
