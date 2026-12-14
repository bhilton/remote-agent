"""Submit a tracked process and validate its identity and result."""

import json
from http.client import IncompleteRead
from threading import Event

from urllib3 import HTTPSConnectionPool
from urllib3.exceptions import (
    HTTPError,
    InvalidChunkLength,
    ProtocolError,
    ReadTimeoutError,
)
from urllib3.response import BaseHTTPResponse

WAIT = "?wait=finished&timeout=60"
WAIT_WITH_OUTPUT = WAIT + "&include_output=true"


def request(
    pool: HTTPSConnectionPool, path: str, body: bytes | None = None
) -> BaseHTTPResponse:
    """Open one process request without implicit retries or redirects."""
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


def process(
    pool: HTTPSConnectionPool, path: str, body: bytes | None = None
) -> dict[str, object]:
    """Read a complete process response."""
    with request(pool, path, body) as response:
        # Reading through http.client directly collapses invalid chunk lengths
        # and truncated chunks into the same IncompleteRead exception.
        process = json.loads(b"".join(response.stream()).decode("utf-8"))
    if not isinstance(process, dict):
        raise ValueError("expected a process object")
    return process


def lost_response(error: BaseException) -> bool:
    """Identify a premature disconnect without treating invalid HTTP as retryable."""
    if isinstance(error, ProtocolError):
        # At EOF between chunks urllib3 reports only this message. Other
        # bare protocol errors may be malformed HTTP.
        if error.args == ("Response ended prematurely",):
            return True
        if not error.args or not isinstance(error.args[-1], BaseException):
            return False
        error = error.args[-1]
    # InvalidChunkLength is also an IncompleteRead.
    return not isinstance(error, InvalidChunkLength) and isinstance(
        error,
        (ConnectionResetError, ConnectionAbortedError, BrokenPipeError, IncompleteRead),
    )


def start(
    pool: HTTPSConnectionPool,
    request_id: str,
    argv: list[str],
    *,
    live: bool = False,
    cancelled: Event | None = None,
) -> dict[str, object]:
    """Replay only an uncertain submission with the identical body."""
    path = "" if live else WAIT_WITH_OUTPUT
    body = json.dumps(
        {
            "request_id": request_id,
            "argv": argv,
            "capture": {"stdout": "file", "stderr": "file"},
        }
    ).encode()
    try:
        return process(pool, path, body)
    except (ProtocolError, ReadTimeoutError) as exc:
        if cancelled is not None and cancelled.is_set():
            raise
        if isinstance(exc, ProtocolError) and not lost_response(exc):
            raise
        return process(pool, path, body)


def summary(process: dict[str, object]) -> dict[str, object]:
    """Keep the remote outcome separate from local retrieval failures."""
    if not isinstance(process.get("outcome"), str) or not process["outcome"]:
        raise ValueError("missing outcome")
    if (process["outcome"] == "exited" or "exit_code" in process) and type(
        process.get("exit_code")
    ) is not int:
        raise ValueError("invalid exit code")
    fields = ("request_id", "id", "outcome", "exit_code", "detail", "interrupt_reason")
    return {name: process[name] for name in fields if name in process}


def identity(record: dict[str, object], request_id: str, pid: str) -> str:
    """Reject an invalid or changed identity before following the process."""
    value = record.get("id")
    if not isinstance(value, str) or not value or value in (".", ".."):
        raise ValueError("invalid process ID")
    if record.get("request_id") != request_id or (pid and value != pid):
        raise ValueError("inconsistent process identity")
    if record.get("state") not in ("accepted", "running", "finished"):
        raise ValueError("invalid process state")
    return value
