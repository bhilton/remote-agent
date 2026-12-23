"""Inspect the agent, run a command or transfer one file through the agent HTTP API."""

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
import transfers
from recovery import Recovery, storage_failed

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


def _inspect(pool: HTTPSConnectionPool) -> dict[str, object]:
    # Preloading can close the response before entering its context manager.
    with pool.urlopen(
        "GET", "/v1/agent", retries=False, redirect=False, preload_content=False
    ) as response:
        if response.status != 200:
            raise ValueError(f"HTTP {response.status}")
        info = response.json()
    if not isinstance(info, dict):
        raise ValueError("expected an agent object")
    instance = info.get("instance_id")
    if not isinstance(instance, str) or not instance:
        raise ValueError("missing or invalid instance_id")
    return info


def _size(stream: object) -> int:
    size = stream.get("size") if isinstance(stream, dict) else None
    if type(size) is not int or size < 0:
        raise ValueError("invalid output size")
    return size


def _prefix(stream: object, file: Path, size: int) -> int:
    if not isinstance(stream, dict) or not isinstance(stream.get("data"), str):
        raise ValueError("missing data")
    prefix = base64.b64decode(stream["data"], validate=True)
    if size < len(prefix) or stream.get("more") is not (size > len(prefix)):
        raise ValueError("inconsistent size")
    if file.write_bytes(prefix) != len(prefix):
        raise OSError("short prefix write")
    return len(prefix)


def _continue_output(
    pool: HTTPSConnectionPool,
    path: str,
    file: Path,
    offset: int,
    size: int,
    limit: float,
    diagnostic: str,
) -> None:
    job = Recovery(diagnostic)

    def fetch() -> None:
        nonlocal offset, size
        start = offset
        with (
            processes.request(pool, f"{path}/{file.name}?offset={start}") as response,
            file.open("ab") as destination,
        ):
            # A compressed body has different offsets from the captured file.
            media = response.headers.get("Content-Type", "").partition(";")[0]
            encoding = response.headers.get("Content-Encoding", "identity")
            if (
                media.strip().lower() != "application/octet-stream"
                or encoding.strip().lower() != "identity"
            ):
                raise ValueError("expected raw output")
            length = response.headers.get("Content-Length", "")
            valid_length = (
                length.isascii()
                and length.isdecimal()
                and "Transfer-Encoding" not in response.headers
                and start + int(length) >= size
            )
            if valid_length:
                # A surviving child can append after the snapshot. Even if this
                # response breaks, the next one must cover that growth.
                size = start + int(length)
            # Preserve delivered bytes even when framing is invalid, but a later
            # disconnect cannot turn malformed headers into a retryable failure.
            try:
                # read1 exposes a partial buffer before the next socket read can fail.
                while chunk := response.read1(65536, decode_content=False):
                    job.check()
                    if destination.write(chunk) != len(chunk):
                        raise OSError("short local write")
                    offset += len(chunk)
                    job.progress()
            except HTTPError as exc:
                if not valid_length:
                    raise ValueError("invalid content length") from exc
                raise
            if not valid_length or offset != size:
                raise ValueError("invalid content length")

    job.run(limit, fetch)


def _output(
    pool: HTTPSConnectionPool,
    process: dict[str, object],
    path: str,
    results: Path,
    limit: float,
    diagnostic: str,
    summary: dict[str, object],
    *,
    waited: bool,
) -> None:
    record, inline = process, True
    if waited:
        try:
            record, inline = processes.final_output(pool, path, process, limit)
        except (ValueError, OSError, HTTPError) as exc:
            print(f"{diagnostic}: {exc}", file=sys.stderr)
            return
        # Cleanup can resolve after the outcome. Only trust a verified lookup.
        if "cleanup" in record:
            summary["cleanup"] = record["cleanup"]

    # Preserve both prefixes before a potentially unlimited first continuation.
    continuations: dict[str, tuple[int, int]] = {}
    for name in ("stdout", "stderr"):
        try:
            stream = record.get(name)
            size = _size(stream)
            minimum = _size(process.get(name))
            # Zero in metadata can also mean a failed stat. Without a prefix
            # only a raw response can confirm an empty stream.
            offset = _prefix(stream, results / name, size) if inline else 0
            if inline and offset == size:
                if offset < minimum:
                    raise ValueError("output shorter than reported at completion")
                summary[name + "_complete"] = True
            else:
                continuations[name] = offset, max(size, minimum)
        except (ValueError, OSError) as exc:
            print(f"{diagnostic} {name}: {exc}", file=sys.stderr)
            if storage_failed(results, exc):
                return
    for name, (offset, size) in continuations.items():
        try:
            _continue_output(
                pool, path, results / name, offset, size, limit, f"{diagnostic} {name}"
            )
            summary[name + "_complete"] = True
        except (ValueError, OSError, HTTPError) as exc:
            print(f"{diagnostic} {name}: {exc}", file=sys.stderr)
            if storage_failed(results, exc):
                break


def _parse(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--agent", required=True)
    for name in ("ca", "cert", "key"):
        parser.add_argument("--" + name, type=Path, required=True)
    actions = parser.add_mutually_exclusive_group(required=True)
    actions.add_argument("--inspect", action="store_true")
    actions.add_argument("--results", type=Path)
    parser.add_argument("--expected-instance-id")
    actions.add_argument(
        "--upload", action="extend", nargs=2, metavar=("LOCAL", "REMOTE")
    )
    actions.add_argument(
        "--download", action="extend", nargs=2, metavar=("REMOTE", "LOCAL")
    )
    parser.add_argument("--resume", action="store_true")
    parser.add_argument("--verify-sha256", action="store_true")
    parser.add_argument("--checksum-timeout", type=float, default=argparse.SUPPRESS)
    parser.add_argument("--live", action="store_true")
    parser.add_argument("--log", action="append", default=[])
    parser.add_argument("--heartbeat-seconds", type=int, default=argparse.SUPPRESS)
    parser.add_argument("--stream-timeout", type=float, default=argparse.SUPPRESS)
    parser.add_argument("--connect-timeout", type=float, default=15)
    parser.add_argument("--read-timeout", type=float, default=90)
    parser.add_argument("--log-drain-timeout", type=float, default=argparse.SUPPRESS)
    parser.add_argument(
        "--submission-recovery-timeout", type=float, default=argparse.SUPPRESS
    )
    parser.add_argument("--recovery-timeout", type=float, default=argparse.SUPPRESS)
    parser.add_argument("command", nargs="*")
    args = parser.parse_args(argv)
    for name, value in vars(args).items():
        if name.endswith("_timeout") and (
            not math.isfinite(value)
            or value < 0
            or (not value and name != "recovery_timeout")
        ):
            parser.error(f"invalid --{name.replace('_', '-')}")
    if args.inspect and hasattr(args, "recovery_timeout"):
        parser.error("--inspect does not support --recovery-timeout")
    args.recovery_timeout = getattr(args, "recovery_timeout", 0)
    if not args.download and (
        args.resume or args.verify_sha256 or hasattr(args, "checksum_timeout")
    ):
        parser.error("resume and verification options require --download")
    if not args.results:
        if args.expected_instance_id is not None:
            parser.error("--expected-instance-id requires --results")
        if (
            args.command
            or args.live
            or args.log
            or any(
                hasattr(args, k)
                for k in (
                    "heartbeat_seconds",
                    "stream_timeout",
                    "log_drain_timeout",
                    "submission_recovery_timeout",
                )
            )
        ):
            parser.error("commands and live options require --results")
        if args.inspect:
            return args
        # A mutually exclusive group still permits repeating the same option.
        if len(args.upload or args.download) != 2:
            parser.error("only one transfer per invocation is supported")
        args.checksum_timeout = getattr(args, "checksum_timeout", 300)
        return args
    if not args.expected_instance_id:
        parser.error("--results requires a nonempty --expected-instance-id")
    if not args.command:
        parser.error("--results requires a command")
    args.submission_recovery_timeout = getattr(
        args, "submission_recovery_timeout", processes.DEFAULT_SUBMISSION_TIMEOUT
    )
    args.heartbeat_seconds = getattr(args, "heartbeat_seconds", 5)
    args.stream_timeout = getattr(args, "stream_timeout", 15)
    args.log_drain_timeout = getattr(args, "log_drain_timeout", 30)
    if not 1 <= args.heartbeat_seconds <= 300:
        parser.error("--heartbeat-seconds must be between 1 and 300")
    if args.stream_timeout <= args.heartbeat_seconds:
        parser.error("--stream-timeout must exceed --heartbeat-seconds")
    if args.read_timeout <= 60:
        parser.error("--read-timeout must exceed 60")
    return args


def main(argv: list[str]) -> int:
    """Return a local status and print the result as JSON."""
    args = _parse(argv)
    request_id = str(uuid.uuid4())
    ids = f"request_id={request_id} expected_instance_id={args.expected_instance_id}"
    diagnostic = ids
    # Keep progress visible to the cancellation handler during collection.
    summary: dict[str, object] = {"stdout_complete": False, "stderr_complete": False}
    if args.inspect:
        diagnostic = "inspect"
    elif args.upload:
        diagnostic = "upload"
    elif args.download:
        diagnostic = f"download (partial path {args.download[1]}.part)"
    try:
        with _connect(
            args.agent,
            args.ca,
            args.cert,
            args.key,
            args.connect_timeout,
            args.read_timeout,
        ) as pool:
            if not args.results:
                result = (
                    _inspect(pool) if args.inspect else transfers.transfer(pool, args)
                )
                print(json.dumps(result))
                return 0
            args.results.mkdir()
            if args.live or args.log:
                live.collect(pool, args, request_id, summary)
            else:
                diagnostic = f"{processes.SUBMISSION_UNKNOWN}\n{ids}"
                submission = processes.start(
                    pool,
                    request_id,
                    args.command,
                    expected_instance_id=args.expected_instance_id,
                    timeout=args.submission_recovery_timeout,
                )
                pid = submission.pid
                diagnostic = f"{ids} id={pid}"
                submission.report_recovery()
                process = submission.record
                path = "/" + quote(pid, safe="")
                waited = process["state"] != "finished"
                if waited:
                    process = processes.wait(
                        pool, path, request_id, pid, args.recovery_timeout
                    )
                summary.update(processes.summary(process))
                diagnostic += " incomplete output"
                _output(
                    pool,
                    process,
                    path,
                    args.results,
                    args.recovery_timeout,
                    diagnostic,
                    summary,
                    waited=waited,
                )
    except processes.SubmissionRefused as exc:
        print(f"{ids} Submission refused: {exc}", file=sys.stderr)
        return 2
    except KeyboardInterrupt:
        if "outcome" in summary:
            print(json.dumps(summary))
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
