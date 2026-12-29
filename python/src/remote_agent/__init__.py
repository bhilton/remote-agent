"""Typed synchronous client for the remote agent HTTPS API."""

from importlib.metadata import version

from ._process import CapturedOutput, InvalidOutput, Process, ProcessPage, Stop
from ._read import ArchiveStream, ReadStream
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
    UploadSourceError,
    VersionMismatchError,
)
from .files import (
    DirectoryResult,
    FileChecksum,
    FileInfo,
    FileListing,
    FilesystemSpace,
    WriteResult,
)
from .inspection import AgentInfo

__version__ = version("remote-agent-client")

__all__ = [
    "AgentConnectionError",
    "AgentError",
    "AgentInfo",
    "AgentTimeoutError",
    "ArchiveStream",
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
    "Process",
    "ProcessPage",
    "ProtocolError",
    "ReadStream",
    "RemoteAgentError",
    "StartRequest",
    "Stop",
    "TLSError",
    "TransientTransportError",
    "TransportError",
    "UploadSourceError",
    "VersionMismatchError",
    "WriteResult",
    "__version__",
    "new_request_id",
]
