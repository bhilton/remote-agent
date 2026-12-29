"""Retain one contiguous workload event file across live and final responses."""

from collections.abc import Callable
from contextlib import suppress
from pathlib import Path, PurePath
from queue import Empty, Queue, ShutDown
from threading import Event, Thread
from time import monotonic, sleep
from typing import Self

from framework import CHUNK, EventDecoder, Phase, Workload, WorkloadEvent
from remote_agent import (
    AgentError,
    Client,
    LogBatch,
    LogData,
    LogFound,
    LogStream,
    ProtocolError,
    RemoteAgentError,
    TransientTransportError,
)


class _Closed(Exception):
    """Supervision ended while waiting for a live response."""


class _Reader:
    """Give each response its own queue so retirement discards late batches."""

    def __init__(self, client: Client, path: str, cursor: str | None, phase: Phase):
        self.phase = phase
        self.number: int | None = None
        self._stream: LogStream | None = None
        self._queue: Queue[LogBatch | Exception | None] = Queue(maxsize=1)
        Thread(target=self._read, args=(client, path, cursor), daemon=True).start()

    def _read(self, client: Client, path: str, cursor: str | None) -> None:
        request = client.logs.follow if self.phase == "live" else client.logs.collect
        with suppress(ShutDown):
            try:
                with request([path], cursor=cursor) as stream:
                    self._stream = stream
                    # A late open hits the retired queue before starting a read.
                    self._queue.put(None)
                    for batch in stream:
                        self._queue.put(batch)
                if self.phase == "live":
                    raise ProtocolError("live observation ended")
                self._queue.put(None)
            except (RemoteAgentError, OSError) as exc:
                self._queue.put(exc)

    def take(self, deadline: float, closed: Event | None = None) -> LogBatch | None:
        """Return a batch or a boundary marker for open and normal exhaustion."""
        # A queue cannot wait on the supervision event as well. Bound only
        # the interruptible waits, including the first marker on reconnect.
        while True:
            if closed is not None and closed.is_set():
                raise _Closed
            remaining = deadline - monotonic()
            if remaining <= 0:
                raise TimeoutError("observation deadline expired")
            try:
                item = self._queue.get(
                    timeout=remaining if closed is None else min(remaining, 0.05)
                )
                break
            except Empty:
                continue
        # Closing supervision can itself wake a stream and produce EOF.
        if closed is not None and closed.is_set():
            raise _Closed
        if monotonic() >= deadline:
            raise TimeoutError("observation deadline expired")
        if isinstance(item, Exception):
            raise item
        return item

    def stop(self) -> None:
        """Wake a blocked queue producer or interrupt the current stream read."""
        self._queue.shutdown(immediate=True)
        if self._stream is not None:
            self._stream.cancel()


class Observer:
    """Save batches and validate complete records on the calling thread."""

    def __init__(
        self,
        client: Client,
        work: Workload,
        remote: PurePath,
        local: Path,
        *,
        offer: Callable[[WorkloadEvent], None] | None = None,
    ):
        self._offer = offer
        self._client = client
        self._path = str(remote)
        self._local = local
        self._decoder = EventDecoder(work)
        self._decode_error: ValueError | RecursionError | None = None
        self._reader: _Reader | None = None
        self._cursor: str | None = None
        self._damaged = False
        self.events: list[WorkloadEvent] = []
        self.offset = 0
        self.live_error: Exception | None = None

    def __enter__(self) -> Self:
        self._output = self._local.open("xb")
        return self

    def __exit__(self, *args: object) -> None:
        self.stop()
        self._output.close()

    def follow(self, deadline: float) -> None:
        """Wait for acceptance before launching the workload."""
        if self._reader is not None or self._damaged or self._decode_error:
            raise ValueError("cannot start live observation")
        if not self._live(deadline, opening=True):
            assert self.live_error is not None
            raise self.live_error

    def receive(self, deadline: float) -> bool:
        """Save one live batch, including a cursor-only update."""
        return self._reader is not None and self._live(deadline, opening=False)

    def observe_until(self, closed: Event) -> None:
        """Consume an accepted follow until supervision ends or live reading fails."""
        try:
            while self._reader is not None and not closed.is_set():
                if not self._live(float("inf"), opening=False, closed=closed):
                    break
        except _Closed:
            pass
        finally:
            self.stop()

    def _accepted(
        self, reader: _Reader, deadline: float, closed: Event | None = None
    ) -> None:
        try:
            reader.take(deadline, closed)
        except AgentError as exc:
            # A refused cursor cannot be retried, even by a different request.
            if exc.code == "invalid_cursor":
                self._damaged = True
            raise

    def _live(
        self, deadline: float, *, opening: bool, closed: Event | None = None
    ) -> bool:
        delay = 0.05
        while monotonic() < deadline:
            try:
                if self._reader is None:
                    self._reader = _Reader(
                        self._client, self._path, self._cursor, "live"
                    )
                    self._accepted(self._reader, deadline, closed)
                    if opening:
                        return True
                batch = self._reader.take(deadline, closed)
                assert batch is not None
                self._save(self._reader, batch)
                if self._decode_error is not None:
                    raise self._decode_error
                return True
            except TransientTransportError:
                self.stop()
                if closed is None:
                    sleep(max(0, min(delay, deadline - monotonic())))
                elif closed.wait(delay):
                    return False
                delay = min(delay * 2, 1)
            except (RemoteAgentError, OSError, ValueError, RecursionError) as exc:
                self.live_error = exc
                break
        else:
            self.live_error = TimeoutError("observation deadline expired")
        self.stop()
        return False

    def stop(self) -> None:
        """Retire live observation without waiting for a blocked open."""
        reader, self._reader = self._reader, None
        if reader is not None:
            reader.stop()

    def drain(self, deadline: float) -> bool:
        """Require fresh file confirmation, a valid ending and normal exhaustion."""
        self.stop()
        if self._damaged or monotonic() >= deadline:
            return False
        reader = _Reader(self._client, self._path, self._cursor, "final")
        try:
            self._accepted(reader, deadline)
            while (batch := reader.take(deadline)) is not None:
                self._save(reader, batch)
            if self._decode_error is not None:
                return False
            self._decoder.finish()
            return reader.number is not None
        except RemoteAgentError, OSError, ValueError, RecursionError:
            return False
        finally:
            reader.stop()

    def _save(self, reader: _Reader, batch: LogBatch) -> None:
        # An invalid observation cannot be repaired by replaying an older cursor.
        self._damaged = True
        pending: list[WorkloadEvent] = []
        for event in batch.events:
            if (
                not isinstance(event, (LogFound, LogData))
                or event.path != self._path
                or event.offset != self.offset
            ):
                raise ValueError("event log discontinuity")
            if isinstance(event, LogFound) and reader.number is None:
                reader.number = event.file
            elif (
                isinstance(event, LogData)
                and event.file == reader.number
                and event.data
            ):
                if self.offset + len(event.data) > CHUNK:
                    raise ValueError("event size limit exceeded")
                if self._output.write(event.data) != len(event.data):
                    raise OSError("short event write")
                self.offset += len(event.data)
                # Later raw records can still establish an artifact failure.
                # Never resume typed delivery after a malformed record.
                if self._decode_error is None:
                    try:
                        pending.extend(self._decoder.feed(event.data, reader.phase))
                    except (ValueError, RecursionError) as exc:
                        self._decode_error = exc
            else:
                raise ValueError("unexpected event file")
        self._output.flush()
        self._cursor = batch.cursor
        self._damaged = False
        self.events.extend(pending)
        if self._offer is not None:
            for record in pending:
                self._offer(record)
