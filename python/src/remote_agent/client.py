"""Synchronous, context-managed access to one assigned HTTPS origin."""

from pathlib import Path
from types import TracebackType
from typing import Self

from ._transport import Transport
from .errors import VersionMismatchError
from .files import Files
from .inspection import AgentInfo, _decode
from .logs import Logs
from .processes import Processes


class Client:
    """Share between threads in one process. Create a new client in each worker.

    Trust only the supplied agent CA. The caller must maintain the assignment
    of the origin because multiple targets can share that CA.
    """

    def __init__(
        self,
        origin: str,
        *,
        ca: Path,
        cert: Path,
        key: Path,
        connect_timeout: float = 15,
        read_timeout: float = 30,
    ) -> None:
        self._transport = Transport(
            origin,
            ca=ca,
            cert=cert,
            key=key,
            connect_timeout=connect_timeout,
            read_timeout=read_timeout,
        )

        self.files = Files(self._transport)
        self.logs = Logs(self._transport)
        self.processes = Processes(self._transport)

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_value: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        self.close()

    def close(self) -> None:
        """Release pooled connections and reject future requests. Safe to repeat."""
        self._transport.close()

    def inspect(self) -> AgentInfo:
        """Read a fresh inspection snapshot even when command admission is blocked."""
        info, _ = self._inspect_document()
        return info

    def _inspect_document(self) -> tuple[AgentInfo, dict[str, object]]:
        # A second request for the example's full JSON could reach a new agent.
        document = self._transport.inspect()
        return _decode(document), document

    @staticmethod
    def require_version(info: AgentInfo, expected_version: str) -> None:
        """Raise VersionMismatchError on an exact pin mismatch without network I/O."""
        if info.version != expected_version:
            raise VersionMismatchError(expected_version, info.version)
