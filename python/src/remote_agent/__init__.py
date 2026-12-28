"""Typed synchronous client for the remote agent HTTPS API."""

from importlib.metadata import version

from ._output import OutputStream
from ._process import CapturedOutput, InvalidOutput, Process, ProcessPage, Stop
from ._start import Capture, StartRequest, new_request_id
from .client import Client
from .errors import (
    AgentConnectionError,
    AgentError,
    AgentTimeoutError,
    ConfigurationError,
    ProtocolError,
    RemoteAgentError,
    TLSError,
    TransientTransportError,
    TransportError,
    VersionMismatchError,
)
from .files import DirectoryResult, FileChecksum, FileInfo, FileListing, FilesystemSpace
from .inspection import AgentInfo

__version__ = version("remote-agent-client")

__all__ = [
    "AgentConnectionError",
    "AgentError",
    "AgentInfo",
    "AgentTimeoutError",
    "Capture",
    "CapturedOutput",
    "Client",
    "ConfigurationError",
    "DirectoryResult",
    "FileChecksum",
    "FileInfo",
    "FileListing",
    "FilesystemSpace",
    "InvalidOutput",
    "OutputStream",
    "Process",
    "ProcessPage",
    "ProtocolError",
    "RemoteAgentError",
    "StartRequest",
    "Stop",
    "TLSError",
    "TransientTransportError",
    "TransportError",
    "VersionMismatchError",
    "__version__",
    "new_request_id",
]
