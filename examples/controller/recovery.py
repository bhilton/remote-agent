"""Shared outage classification and backoff for commands and file transfers."""

import errno
import random
import socket
import ssl
import sys
from collections.abc import Callable
from dataclasses import dataclass
from http.client import IncompleteRead
from math import inf
from pathlib import Path
from time import monotonic, sleep

from urllib3.exceptions import (
    ConnectTimeoutError,
    HTTPError,
    InvalidChunkLength,
    NewConnectionError,
    ProtocolError,
    ReadTimeoutError,
    SSLError,
)

from remote_agent import TransientTransportError


def storage_failed(results: Path, error: BaseException) -> bool:
    """Stop all collection only if the storage failure affects other streams."""
    return isinstance(error, OSError) and (
        error.errno in (errno.ENOSPC, errno.EROFS, getattr(errno, "EDQUOT", -1))
        or not results.is_dir()
    )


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


def transient(error: BaseException) -> bool:
    """Recognize interrupted connections while rejecting protocol and TLS errors."""
    if isinstance(error, NewConnectionError):
        error = error.__cause__ or error
    elif isinstance(error, (ConnectTimeoutError, ReadTimeoutError)):
        return True
    # A dropped handshake can reach us wrapped by urllib3. Retry only
    # unexpected EOF, never a TLS alert or a certificate rejection.
    if isinstance(error, SSLError):
        return bool(error.args) and isinstance(error.args[0], ssl.SSLEOFError)
    if lost_response(error):
        return True
    if (
        isinstance(error, ProtocolError)
        and error.args
        and isinstance(error.args[-1], OSError)
    ):
        error = error.args[-1]
    if isinstance(error, socket.gaierror):
        return error.errno == socket.EAI_AGAIN
    return isinstance(error, (ConnectionError, TimeoutError, ssl.SSLEOFError)) or (
        isinstance(error, OSError)
        and error.errno in (errno.ENETUNREACH, errno.EHOSTUNREACH, errno.ENETDOWN)
    )


@dataclass
class Backoff:
    """Schedule one immediate retry, then jittered delays for a single outage."""

    name: str
    deadline: float = inf
    retry: float = inf
    ceiling: float = 0

    def reset(self) -> None:
        """End the outage once the caller observes progress."""
        self.deadline = inf
        self.ceiling = 0

    def lost(self, limit: float, now: float) -> None:
        """Track an outage until the caller observes progress."""
        if not self.ceiling:
            self.deadline = now + limit if limit else inf
            self.retry = now
            self.ceiling = 1
        else:
            self.retry = now + random.uniform(self.ceiling / 2, self.ceiling)
            self.ceiling = min(30, self.ceiling * 2)


class Recovery(Backoff):
    """Recover synchronous requests while keeping local I/O failures terminal."""

    _failure: type[Exception] = HTTPError

    def check(self) -> None:
        """Reject late reads before retaining bytes."""
        if self.deadline != inf and monotonic() >= self.deadline:
            raise ValueError(f"{self.name} recovery timeout")

    def progress(self) -> None:
        """Reset the outage only after actual progress."""
        self.check()
        if self.ceiling:
            print(f"{self.name} recovered", file=sys.stderr)
            self.reset()

    def run[T](self, limit: float, attempt: Callable[[], T]) -> T:
        """Retry transient communication failures until the outage expires."""
        while True:
            self.check()
            try:
                result = attempt()
                self.check()
                return result
            except self._failure as exc:
                if isinstance(exc, HTTPError) and not transient(exc):
                    raise
                if not self.ceiling:
                    print(f"{self.name} connection lost: {exc}", file=sys.stderr)
                self.lost(limit, monotonic())
                sleep(max(0, min(self.retry, self.deadline) - monotonic()))


class CommandRecovery(Recovery):
    """Only the client can identify interruptions on a typed command call."""

    _failure = TransientTransportError
