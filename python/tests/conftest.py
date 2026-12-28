"""Shared fixtures for scripted client requests."""

from collections.abc import Iterator
from pathlib import Path
from unittest.mock import MagicMock, patch

import pytest

from remote_agent import Client


@pytest.fixture
def send() -> Iterator[MagicMock]:
    """Substitute only the HTTPS exchange, preserving transport validation."""
    with patch("urllib3.HTTPSConnectionPool.urlopen") as send:
        yield send


@pytest.fixture
def client(send: MagicMock) -> Iterator[Client]:
    """Share one connection pool across calls in a test."""
    with (
        patch("remote_agent._transport.tls_context"),
        Client(
            "https://target", ca=Path("ca"), cert=Path("cert"), key=Path("key")
        ) as agent,
    ):
        yield agent
