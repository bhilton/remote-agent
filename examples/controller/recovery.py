"""Shared storage checks and retry scheduling for commands and file transfers."""

import errno
import random
import sys
from collections.abc import Callable
from dataclasses import dataclass
from math import inf
from pathlib import Path
from time import monotonic, sleep

from remote_agent import TransientTransportError


def storage_failed(results: Path, error: BaseException) -> bool:
    """Stop all collection only if the storage failure affects other streams."""
    return isinstance(error, OSError) and (
        error.errno in (errno.ENOSPC, errno.EROFS, getattr(errno, "EDQUOT", -1))
        or not results.is_dir()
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
            except TransientTransportError as exc:
                if not self.ceiling:
                    print(f"{self.name} connection lost: {exc}", file=sys.stderr)
                self.lost(limit, monotonic())
                sleep(max(0, min(self.retry, self.deadline) - monotonic()))
