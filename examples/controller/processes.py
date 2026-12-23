"""Submit a tracked process and validate its identity and result."""

import json
import sys
from threading import Event
from time import monotonic

from urllib3 import HTTPSConnectionPool
from urllib3.exceptions import HTTPError
from urllib3.response import BaseHTTPResponse

from recovery import Backoff, Recovery, transient

DEFAULT_SUBMISSION_TIMEOUT = 300
WAIT = "?wait=finished&timeout=60"
WAIT_WITH_OUTPUT = WAIT + "&include_output=true"


class _InternalError(ValueError):
    """An HTTP 500 with the agent's structured internal error code."""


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
        else:
            if (
                response.status == 500
                and error["code"] == "internal"
                and isinstance(error["message"], str)
            ):
                raise _InternalError(f"HTTP 500: {reason}")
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


def start(
    pool: HTTPSConnectionPool,
    request_id: str,
    argv: list[str],
    *,
    expected_instance_id: str,
    live: bool = False,
    timeout: float = DEFAULT_SUBMISSION_TIMEOUT,
    cancelled: Event | None = None,
) -> dict[str, object]:
    """Replay only an uncertain submission with the identical body."""
    path = "" if live else WAIT_WITH_OUTPUT
    body = json.dumps(
        {
            "request_id": request_id,
            "expected_instance_id": expected_instance_id,
            "argv": argv,
            "capture": {"stdout": "file", "stderr": "file"},
        }
    ).encode()
    stopped = cancelled or Event()
    job = Backoff(f"request_id={request_id} submission")
    while True:
        try:
            # A late submission reply still resolves the outstanding request.
            record = process(pool, path, body)
        except (HTTPError, OSError) as exc:
            if stopped.is_set() or not transient(exc):
                raise
            now = monotonic()
            if not job.ceiling:
                print(f"{job.name} connection lost: {exc}", file=sys.stderr)
            elif job.ceiling == 1 and now < job.deadline:
                print(f"{job.name} backoff: {exc}", file=sys.stderr)
            job.lost(timeout, now)
            path = "" if live else "?include_output=true"
            delay = min(job.retry, job.deadline) - monotonic()
            if stopped.wait(max(0, delay)):
                raise
            if monotonic() >= job.deadline:
                raise ValueError(
                    f"submission recovery timeout, command may have started: {exc}"
                ) from exc
        else:
            if job.ceiling:
                print(f"{job.name} recovered", file=sys.stderr)
            return record


def wait(
    pool: HTTPSConnectionPool, path: str, request_id: str, pid: str, limit: float
) -> dict[str, object]:
    """Probe without a long wait during an outage so recovery can be confirmed."""
    job = Recovery(f"request_id={request_id} id={pid} process")

    def lookup() -> dict[str, object]:
        query = "" if job.ceiling else WAIT
        record = process(pool, path + query)
        identity(record, request_id, pid)
        return record

    while True:
        record = job.run(limit, lookup)
        job.progress()
        if record["state"] == "finished":
            return record


def final_output(
    pool: HTTPSConnectionPool, path: str, finished: dict[str, object], limit: float
) -> tuple[dict[str, object], bool]:
    """Return a matching final record and whether it includes inline output."""
    job = Recovery(f"request_id={finished['request_id']} id={finished['id']} output")
    inline = True
    try:
        record = job.run(limit, lambda: process(pool, path + "?include_output=true"))
    except _InternalError as exc:
        # Either file can fail the combined read. Raw reads carry no identity,
        # so verify the record first, under the same outage deadline.
        job.check()
        print(f"{job.name}: {exc}, verifying before separate reads", file=sys.stderr)
        inline = False
        record = job.run(limit, lambda: process(pool, path))
    result = summary(record)
    if record.get("state") != "finished" or any(
        result.get(key) != finished.get(key)
        for key in ("id", "request_id", "outcome", "exit_code")
    ):
        raise ValueError("inconsistent finished process")
    job.progress()
    return record, inline


def summary(process: dict[str, object]) -> dict[str, object]:
    """Keep the remote outcome separate from local retrieval failures."""
    if not isinstance(process.get("outcome"), str) or not process["outcome"]:
        raise ValueError("missing outcome")
    if (process["outcome"] == "exited" or "exit_code" in process) and type(
        process.get("exit_code")
    ) is not int:
        raise ValueError("invalid exit code")
    fields = (
        "request_id",
        "id",
        "outcome",
        "exit_code",
        "detail",
        "interrupt_reason",
        "cleanup",
    )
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
