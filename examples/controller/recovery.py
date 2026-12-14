"""Shared outage classification and backoff for live reads and file transfers."""

import errno
import random
import socket
import ssl
from dataclasses import dataclass
from http.client import IncompleteRead
from math import inf

from urllib3.exceptions import (
    ConnectTimeoutError,
    InvalidChunkLength,
    NewConnectionError,
    ProtocolError,
    ReadTimeoutError,
    SSLError,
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
