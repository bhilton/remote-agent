"""Typed synchronous client for the remote agent HTTPS API."""

from importlib.metadata import version

from .client import Client
from .errors import (
    AgentConnectionError,
    AgentError,
    AgentTimeoutError,
    ConfigurationError,
    ProtocolError,
    RemoteAgentError,
    TLSError,
    TransportError,
    VersionMismatchError,
)
from .inspection import AgentInfo

__version__ = version("remote-agent-client")

__all__ = [
    "AgentConnectionError",
    "AgentError",
    "AgentInfo",
    "AgentTimeoutError",
    "Client",
    "ConfigurationError",
    "ProtocolError",
    "RemoteAgentError",
    "TLSError",
    "TransportError",
    "VersionMismatchError",
    "__version__",
]
