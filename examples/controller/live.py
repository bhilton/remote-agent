"""Monitor one command and collect its streams independently."""

import argparse
import sys
from contextlib import suppress
from dataclasses import dataclass, field
from math import inf
from queue import Empty, Full, Queue
from threading import Event, Thread
from time import monotonic
from urllib.parse import quote, urlencode

from urllib3 import HTTPSConnectionPool, Timeout
from urllib3.response import BaseHTTPResponse

import frames
import processes
from recovery import Backoff, storage_failed, transient
from remote_agent import Client, Process, StartRequest, TransientTransportError


def _check_stream(response: BaseHTTPResponse, media: str) -> None:
    if response.status != 200:
        raise ValueError(f"HTTP {response.status}")
    headers = response.headers
    types = headers.getlist("Content-Type")
    if len(types) != 1 or types[0].split(";")[0].strip().lower() != media:
        raise ValueError(f"expected {media}")
    # With no unambiguous end marker, a broken connection at a frame
    # boundary could be mistaken for a complete collection.
    length = headers.get("Content-Length")
    transfer = headers.get("Transfer-Encoding")
    if transfer is not None:
        if transfer.lower() != "chunked" or length is not None:
            raise ValueError("invalid stream transfer encoding")
    elif (
        length is None
        or not length.isascii()
        or not length.isdecimal()
        or response.length_remaining is None
    ):
        raise ValueError("invalid stream content length")


@dataclass
class _Job(Backoff):
    attempt: _Attempt | None = None


type Message = (
    processes.Submission | Process | bytes | frames.Batch | BaseException | str | None
)


@dataclass
class _Attempt:
    name: str
    queue: Queue[tuple[_Attempt, Message]]
    stopped: Event = field(default_factory=Event)
    response: BaseHTTPResponse | None = None

    def cancel(self) -> None:
        self.stopped.set()
        if self.response is not None:
            # Never close a buffered reader in another thread while it holds
            # its read lock. shutdown wakes it so the reader can close itself.
            with suppress(OSError, ValueError, RuntimeError):
                self.response.shutdown()

    def send(self, message: Message) -> None:
        while not self.stopped.is_set():
            try:
                self.queue.put((self, message), timeout=0.1)
                return
            except Full:
                continue

    def run(
        self,
        collection: _Collection,
        path: str,
        probe: bool,
        offset: int,
        once: bool,
    ) -> None:
        try:
            if self.stopped.is_set():
                return
            if self.name == "start":
                self.send(
                    processes.start(
                        collection.client,
                        collection.request,
                        live=True,
                        timeout=collection.args.submission_recovery_timeout,
                        cancelled=self.stopped,
                    )
                )
            elif self.name == "process":
                self.send(
                    processes.lookup(
                        collection.client,
                        collection.request.request_id,
                        collection.pid,
                        probe=probe,
                    )
                )
            else:
                self._stream(collection.pool, collection.args, path, offset, once)
                self.send(None)
        except BaseException as exc:
            self.send(exc)

    def _stream(
        self,
        pool: HTTPSConnectionPool,
        args: argparse.Namespace,
        path: str,
        offset: int,
        once: bool,
    ) -> None:
        logs = self.name == "logs"
        media = "application/vnd.remote-agent." + ("follow" if logs else "output")
        with pool.urlopen(
            "GET",
            path,
            retries=False,
            redirect=False,
            preload_content=False,
            # A socket interrupted during final collection must never be
            # reused for another operation.
            headers={"Connection": "close", "Accept": media},
            timeout=Timeout(connect=args.connect_timeout, read=args.stream_timeout),
        ) as response:
            self.response = response
            if self.stopped.is_set():
                return
            _check_stream(response, media)
            chunks = response.stream(65536, decode_content=False)
            if logs:
                self.send("accepted")
            messages = (
                frames.batches(chunks, once) if logs else frames.output(chunks, offset)
            )
            for message in messages:
                self.send(message)
                if self.stopped.is_set():
                    return


class _StorageFailure(Exception):
    """Results can no longer be stored for any operation."""


class _Collection:
    def __init__(
        self,
        client: Client,
        pool: HTTPSConnectionPool,
        args: argparse.Namespace,
        request: StartRequest,
        summary: dict[str, object],
    ):
        self.client = client
        self.pool = pool
        self.args = args
        self.request = request
        self.pid = ""
        self.jobs: dict[str, _Job] = {}
        self.messages: Queue[tuple[_Attempt, Message]] = Queue(8)
        self.logs = frames.Logs(args.results / "logs")
        self.offsets = {"stdout": 0, "stderr": 0}
        self.drain = inf
        self.summary = summary
        if args.log:
            self.summary["logs_complete"] = False

    def _report(self, name: str, message: object) -> None:
        ids = f"request_id={self.request.request_id}"
        if self.pid:
            ids += f" id={self.pid}"
        print(f"{ids} {name}: {message}", file=sys.stderr)

    def _launch(self, name: str) -> None:
        job = self.jobs.setdefault(name, _Job(name))
        job.retry = inf
        attempt = _Attempt(name, self.messages)
        job.attempt = attempt
        path = ""
        once = self.drain != inf
        offset = self.offsets.get(name, 0)
        if name == "logs":
            params = [("path", pattern) for pattern in self.args.log]
            if self.logs.cursor:
                params.append(("cursor", self.logs.cursor))
            params.append(
                ("once", "true")
                if once
                else ("heartbeat_seconds", str(self.args.heartbeat_seconds))
            )
            path = "/v1/follow?" + urlencode(params)
        elif name in self.offsets:
            pid = quote(self.pid, safe="")
            path = (
                f"/v1/processes/{pid}/{name}?follow=true&offset={offset}"
                f"&heartbeat_seconds={self.args.heartbeat_seconds}"
            )
        # DNS and waiting for headers cannot be interrupted by shutting
        # down a response. Only the coordinator can write evidence.
        Thread(
            target=attempt.run,
            args=(self, path, bool(job.ceiling), offset, once),
            daemon=True,
        ).start()

    def _fail(self, name: str, error: BaseException) -> None:
        self._stop(name)
        self._report(name, error)
        if name == "process" or (
            name == "logs" and not self.pid and "start" not in self.jobs
        ):
            raise ValueError(f"{name} failed") from error
        if storage_failed(self.args.results, error):
            raise _StorageFailure from error

    def _stop(self, name: str) -> None:
        job = self.jobs.pop(name, None)
        if job and job.attempt:
            job.attempt.cancel()

    def _process(self, record: Process, *, first: bool) -> None:
        if record.state == "finished":
            self.summary.update(processes.summary(record))
            if "logs" in self.jobs:
                self.drain = monotonic() + self.args.log_drain_timeout
                job = self.jobs["logs"]
                if job.attempt:
                    job.attempt.cancel()
                self._launch("logs")
        else:
            self._launch("process")
        if first:
            for name in self.offsets:
                try:
                    (self.args.results / name).touch(exist_ok=False)
                except OSError as exc:
                    self._fail(name, exc)
                else:
                    self._launch(name)

    def _receive(self, job: _Job, message: Message) -> None:
        name = job.name
        if isinstance(message, BaseException):
            if name == "start" or not isinstance(message, Exception):
                if isinstance(message, processes.SubmissionRefused):
                    del self.jobs[name]
                raise message
            retry = (
                isinstance(message, TransientTransportError)
                if name == "process"
                else transient(message)
            )
            if retry:
                if not job.ceiling:
                    self._report(name, f"connection lost: {message}")
                job.lost(self.args.recovery_timeout, monotonic())
                job.attempt = None
            else:
                self._fail(name, message)
            return
        if message == "accepted":
            self.logs.begin()
            if not self.pid and "start" not in self.jobs:
                self._launch("start")
            return
        if message is None:
            if job.ceiling:
                self._report(name, "connection recovered")
            del self.jobs[name]
            self.summary[name + "_complete"] = name != "logs" or self.logs.complete
            return
        if isinstance(message, (processes.Submission, Process)):
            if isinstance(message, processes.Submission):
                record = message.record
                self.pid = record.id
                message.report_recovery()
            else:
                record = message
            del self.jobs[name]
            self._process(record, first=name == "start")
        elif isinstance(message, frames.Batch):
            before = self.logs.complete
            try:
                self.logs.commit(message)
            except (ValueError, OSError) as exc:
                self._fail(name, exc)
                return
            if before and not self.logs.complete:
                self._report(name, "possible loss, see events.jsonl")
        elif isinstance(message, bytes) and message:
            try:
                with (self.args.results / name).open("ab") as file:
                    self.offsets[name] += file.write(message)
            except OSError as exc:
                self._fail(name, exc)
                return
        if job.ceiling:
            self._report(name, "connection recovered")
            job.reset()

    def _schedule(self) -> float:
        wake = inf
        now = monotonic()
        for job in list(self.jobs.values()):
            if job.name == "logs" and now >= self.drain:
                self._fail(job.name, ValueError("log drain deadline expired"))
            elif now >= job.deadline:
                self._fail(job.name, ValueError("recovery deadline expired"))
            else:
                if job.retry <= now:
                    self._launch(job.name)
                wake = min(wake, job.retry, job.deadline)
        if "logs" in self.jobs:
            wake = min(wake, self.drain)
        return wake

    def run(self) -> None:
        try:
            if self.args.log:
                self.logs.directory.mkdir()
                self._launch("logs")
            else:
                self._launch("start")
            while self.jobs:
                wake = self._schedule()
                if not self.jobs:
                    break
                try:
                    # A finite wait also lets Windows deliver Ctrl+C.
                    attempt, message = self.messages.get(
                        timeout=max(0, min(1, wake - monotonic()))
                    )
                except Empty:
                    continue
                self._schedule()
                job = self.jobs.get(attempt.name)
                if not job or job.attempt is not attempt:
                    continue
                self._receive(job, message)
        except KeyboardInterrupt:
            if self.pid:
                self._report("process", "monitoring interrupted")
            raise
        except _StorageFailure as exc:
            if "outcome" not in self.summary:
                raise ValueError("results storage unavailable") from exc
        finally:
            # The coordinator can exit while the POST worker is still blocked.
            pending = "start" in self.jobs and not self.pid
            for name in list(self.jobs):
                self._stop(name)
            if pending:
                print(processes.SUBMISSION_UNKNOWN, file=sys.stderr)


def collect(
    client: Client,
    pool: HTTPSConnectionPool,
    args: argparse.Namespace,
    request: StartRequest,
    summary: dict[str, object],
) -> None:
    """Record the outcome and confirmed completions as they become known."""
    _Collection(client, pool, args, request, summary).run()
