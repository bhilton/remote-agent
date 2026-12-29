"""Public failures exposed by the synchronous client."""


class RemoteAgentError(Exception):
    """Base class for client and agent failures."""

    # Keep constructor arguments in Exception.args. Worker processes use
    # them to reconstruct exceptions when delivering failures to the parent.


class ConfigurationError(RemoteAgentError):
    """The client configuration, credentials or current state prevent a call."""


class UploadSourceError(RemoteAgentError):
    """The local reader could not supply the requested upload bytes."""


class TLSError(RemoteAgentError):
    """The TLS session failed or the peer could not be authenticated."""


class ProtocolError(RemoteAgentError):
    """The response violates the HTTP API contract."""


class TransportError(RemoteAgentError):
    """The client could not complete an HTTP exchange."""


class TransientTransportError(TransportError):
    """Communication may recover. The caller decides whether replay is safe."""


class AgentConnectionError(TransientTransportError):
    """A connection to the agent could not be established or was lost."""


class AgentTimeoutError(TransientTransportError):
    """A connect or read timeout expired."""


class AgentError(RemoteAgentError):
    """The agent returned a structured API error."""

    def __init__(self, status: int, code: str, message: str) -> None:
        self.status = status
        self.code = code
        self.message = message
        super().__init__(status, code, message)

    def __str__(self) -> str:
        return f"HTTP {self.status} {self.code}: {self.message}"


class VersionMismatchError(RemoteAgentError):
    """An inspected version differs from the caller's explicit pin."""

    def __init__(self, expected: str, actual: str) -> None:
        self.expected = expected
        self.actual = actual
        super().__init__(expected, actual)

    def __str__(self) -> str:
        return f"expected agent version {self.expected!r}, received {self.actual!r}"


class StreamCancelledError(RemoteAgentError):
    """The caller interrupted a live stream."""
