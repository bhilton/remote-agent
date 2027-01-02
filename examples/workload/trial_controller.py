"""One trial controller for both manifests. No tool names or operation policies."""

import json
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from threading import Event
from time import monotonic
from unittest.mock import patch

import prepared
import prepared_evidence
import supervision
from remote_agent import LogData, LogFound, StreamCancelledError


class Events:
    """Keep the first failure even when later operations succeed."""

    def __init__(self, attempt):
        self.attempt = attempt
        self.raw = b""
        self.events = []
        self.failed = False
        self.terminal = None

    def add(self, data):
        """Decode only whole lines from this bounded trial file."""
        self.raw += data
        assert len(self.raw) <= 2048
        for line in self.raw.split(b"\n")[len(self.events) : -1]:
            attempt, seq, kind, value = json.loads(line)
            assert (
                attempt == self.attempt
                and seq == len(self.events) + 1
                and not self.terminal
            )
            assert kind in ("progress", "failure", "terminal")
            if kind == "failure":
                self.failed = True
            if kind == "terminal":
                assert value in ("failed", "passed")
                assert not self.failed or value == "failed"
                self.terminal = value
            self.events.append((kind, value))
            yield line + b"\n"


class Controller:
    """Run one trusted input and isolate the optional callback from supervision."""

    def __init__(self, directory, callback, budget):
        self.directory = directory
        self.callback = callback
        self.budget = budget
        self.expired = False
        self.killed = False
        self.delivery = "unknown"
        self.live_count = 0
        self.finished = Event()

    def _follow(self, stream):
        try:
            for batch in stream:
                for e in batch.events:
                    if isinstance(e, LogFound):
                        continue
                    assert isinstance(e, LogData) and e.offset == len(self.live.raw)
                    for line in self.live.add(e.data):
                        self.worker.stdin.write(line)
                        self.worker.stdin.flush()
                        self.live_count += 1
        except StreamCancelledError:
            pass

    def _deadline(self, client, pid):
        if not self.finished.wait(max(0, self.until - monotonic())):
            self.expired = True
            self.stop_at = monotonic()
            stop = client.processes.stop(pid)
            assert stop.id == pid and stop.stop.reason == "client"

    def _collect(self, client, workspace, phase, attempt, digest, seconds):
        if phase == "prepare":
            return self.collect(client, workspace, phase, attempt, digest, seconds)
        with client.files.read(str(workspace / "events.jsonl")) as stream:
            assert stream.end_offset <= 2048
            raw = b"".join(stream)
        self.final = Events(attempt)
        lines = list(self.final.add(raw))
        assert raw.startswith(self.live.raw)
        # Only this tiny, bounded fixture stream is sent down the worker pipe.
        for line in lines[self.live_count :]:
            self.worker.stdin.write(line)
        self.worker.stdin.close()
        complete = self.final.terminal is not None and raw.endswith(b"\n")
        verdict = (
            "failed" if self.final.failed else self.final.terminal or "indeterminate"
        )
        return prepared_evidence.Evidence(complete, verdict, {"events.jsonl": raw})

    def run(self, client, **inputs):
        """Use the same supervisor and event collector for every project."""
        start = client.processes.start
        supervise = supervision.supervise
        self.collect = prepared_evidence.collect

        def submit(request):
            proc = start(request)
            if request.argv[1] == "run":
                self.guard = pool.submit(self._deadline, client, proc.id)
            return proc

        def observe(client, request, **kw):
            if request.argv[1] == "prepare":
                return supervise(client, request, **kw)
            path = (
                Path(request.argv[request.argv.index("--workspace") + 1])
                / "events.jsonl"
            )
            self.live = Events(request.argv[request.argv.index("--attempt") + 1])
            with client.logs.follow([str(path)], heartbeat_seconds=1) as stream:
                reading = pool.submit(self._follow, stream)
                self.started = monotonic()
                self.until = self.started + self.budget
                try:
                    result = supervise(client, request, **kw)
                    self.observed = monotonic()
                    assert self.worker.poll() is None
                finally:
                    self.finished.set()
                    stream.cancel()
                reading.result(timeout=5)
                self.guard.result(timeout=10)
                return result

        # Bypass Windows venv redirectors so kill targets the actual callback.
        self.worker = subprocess.Popen(
            [
                sys._base_executable,
                "-I",
                "trial_callback.py",
                self.directory,
                self.callback,
            ],
            stdin=subprocess.PIPE,
        )
        try:
            with (
                ThreadPoolExecutor(2) as pool,
                patch.object(client.processes, "start", submit),
                patch.object(supervision, "supervise", observe),
                patch.object(prepared_evidence, "collect", self._collect),
            ):
                result = prepared.run_prepared(client=client, **inputs)
            try:
                if self.worker.wait(timeout=0.5) == 0:
                    assert (self.directory / "delivered").read_bytes() == self.final.raw
                    self.delivery = "complete"
            except subprocess.TimeoutExpired:
                self.killed = True
            return result
        finally:
            if self.worker.poll() is None:
                self.worker.kill()
                self.worker.wait(timeout=5)
