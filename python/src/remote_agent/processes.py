"""Submit commands and observe them by process ID."""

from collections.abc import Mapping
from urllib.parse import quote, urlencode

from ._live import OutputStream
from ._process import (
    _STATES,
    Process,
    ProcessPage,
    _State,
    decode_page,
    decode_process,
)
from ._read import ReadStream
from ._start import StartRequest, _freeze
from ._transport import Transport
from .errors import ConfigurationError, ProtocolError


def _query(wait_seconds: int | None, include_output: bool) -> str:
    if not isinstance(include_output, bool):
        raise ConfigurationError("include_output must be a boolean")
    options = []
    if wait_seconds is not None:
        if type(wait_seconds) is not int or not 0 <= wait_seconds <= 3600:
            raise ConfigurationError("wait must be 0 through 3600 whole seconds")
        options.append(f"wait=finished&timeout={wait_seconds}")
    if include_output:
        options.append("include_output=true")
    return "?" + "&".join(options) if options else ""


def _path(process_id: str) -> str:
    # Quoting leaves dot segments intact, allowing path normalization.
    if not isinstance(process_id, str) or process_id in ("", ".", ".."):
        raise ConfigurationError("invalid process ID")
    try:
        return "/v1/processes/" + quote(process_id, safe="")
    except UnicodeEncodeError as exc:
        raise ConfigurationError("invalid process ID") from exc


def _identified(
    data: dict[str, object], process_id: str, include_output: bool
) -> Process:
    process = decode_process(data, include_output=include_output)
    if process.id != process_id:
        raise ProtocolError("response has a different process ID")
    return process


class Processes:
    """Manage commands through the owning client's HTTPS connection pool."""

    def __init__(self, transport: Transport) -> None:
        self._transport = transport

    def start(
        self,
        request: StartRequest,
        *,
        wait_seconds: int | None = None,
        include_output: bool = False,
    ) -> Process:
        """Submit once. After a lost reply, reuse the original request for recovery."""
        if not isinstance(request, StartRequest):
            raise ConfigurationError("start requires a StartRequest")
        path = "/v1/processes" + _query(wait_seconds, include_output)
        data = self._transport.process(path, request._encoded)
        process = decode_process(data, include_output=include_output)
        if process.request_id != request.request_id:
            raise ProtocolError("start response has a different request ID")
        return process

    def get(
        self,
        process_id: str,
        *,
        wait_seconds: int | None = None,
        include_output: bool = False,
    ) -> Process:
        """Look up a process, optionally waiting once for completion."""
        path = _path(process_id) + _query(wait_seconds, include_output)
        return _identified(self._transport.process(path), process_id, include_output)

    def wait(
        self,
        process_id: str,
        *,
        timeout_seconds: int = 20,
        include_output: bool = False,
    ) -> Process:
        """Wait once. The process may still be running when the wait expires."""
        if timeout_seconds is None:
            raise ConfigurationError("wait requires a timeout")
        return self.get(
            process_id, wait_seconds=timeout_seconds, include_output=include_output
        )

    def list(
        self,
        *,
        state: _State | None = None,
        labels: Mapping[str, str] | None = None,
        limit: int = 100,
        after: str | None = None,
    ) -> ProcessPage:
        """Fetch one page. Continue with next even when no process matched."""
        if type(limit) is not int or not 1 <= limit <= 1000:
            raise ConfigurationError("limit must be an integer from 1 to 1000")
        options = [("limit", str(limit))]
        # urlencode calls str(), which can replace an enum's JSON value with its name.
        if state is not None:
            if not isinstance(state, str) or state not in _STATES:
                raise ConfigurationError("invalid process state")
            options.append(("state", str.__str__(state)))
        if after is not None:
            if not isinstance(after, str) or not after:
                raise ConfigurationError("invalid after position")
            options.append(("after", str.__str__(after)))
        if labels is not None:
            for name, value in _freeze("labels", labels).items():
                options.append(("label", "=".join((name, value))))
        try:
            path = "/v1/processes?" + urlencode(options)
        except UnicodeEncodeError as exc:
            raise ConfigurationError("invalid Unicode in process query") from exc
        return decode_page(self._transport.process_page(path), limit, after)

    def stop(self, process_id: str) -> Process:
        """Request a stop once. Wait separately to observe completion."""
        path = _path(process_id) + "/stop"
        status, data = self._transport.stop(path)
        process = _identified(data, process_id, include_output=False)
        # A command can exit between stop publication and the 202 snapshot.
        if status == 200 and process.state != "finished":
            raise ProtocolError("unfinished process in HTTP 200 stop response")
        if status == 202 and process.stop is None:
            raise ProtocolError("missing stop in HTTP 202 response")
        return process

    def remove(self, process_id: str) -> None:
        """Delete a finished record and its output, releasing its request ID."""
        self._transport.remove(_path(process_id))

    def stdout(self, process_id: str, *, offset: int = 0) -> ReadStream:
        """Open a snapshot of captured stdout starting at the given byte offset."""
        return ReadStream(self._transport, _path(process_id) + "/stdout", offset)

    def stderr(self, process_id: str, *, offset: int = 0) -> ReadStream:
        """Open a snapshot of separately captured stderr at the given byte offset."""
        return ReadStream(self._transport, _path(process_id) + "/stderr", offset)

    def follow_stdout(
        self,
        process_id: str,
        *,
        offset: int = 0,
        heartbeat_seconds: int = 5,
        read_timeout: float | None = None,
    ) -> OutputStream:
        """Follow captured stdout and heartbeats from a byte offset in one request."""
        return OutputStream(
            self._transport,
            _path(process_id) + "/stdout",
            offset,
            heartbeat_seconds,
            read_timeout,
        )

    def follow_stderr(
        self,
        process_id: str,
        *,
        offset: int = 0,
        heartbeat_seconds: int = 5,
        read_timeout: float | None = None,
    ) -> OutputStream:
        """Follow captured stderr and heartbeats from a byte offset in one request."""
        return OutputStream(
            self._transport,
            _path(process_id) + "/stderr",
            offset,
            heartbeat_seconds,
            read_timeout,
        )
