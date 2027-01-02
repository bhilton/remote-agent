"""Verify credential isolation and validation before opening a connection."""

import datetime as dt
import http.client
import socket
import ssl
from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from threading import Event
from time import monotonic
from unittest.mock import DEFAULT, MagicMock, patch

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ed25519
from urllib3 import HTTPHeaderDict, HTTPResponse

from remote_agent import (
    AgentTimeoutError,
    Client,
    ConfigurationError,
    OutputHeartbeat,
    StreamCancelledError,
    _tls,
)
from remote_agent._tls import tls_context


def _certificate(
    key: ed25519.Ed25519PrivateKey, *, ca: bool, issued_at: dt.datetime | None = None
) -> bytes:
    name = x509.Name([x509.NameAttribute(x509.NameOID.COMMON_NAME, "test")])
    now = issued_at or dt.datetime.now(dt.UTC)
    return (
        x509.CertificateBuilder()
        .issuer_name(name)
        .subject_name(name)
        .public_key(key.public_key())
        .serial_number(1)
        # On Windows the TLS verifier can see an earlier time than the issuer.
        .not_valid_before(now - dt.timedelta(hours=1))
        .not_valid_after(now + dt.timedelta(days=1))
        .add_extension(x509.BasicConstraints(ca=ca, path_length=None), critical=True)
        .sign(key, None)
        .public_bytes(serialization.Encoding.PEM)
    )


def test_credentials(tmp_path: Path) -> None:
    """Trust only the provided CA and reject encrypted keys without prompting."""
    key = ed25519.Ed25519PrivateKey.generate()
    ca = tmp_path / "ca.pem"
    ca.write_bytes(_certificate(key, ca=True))
    cert = tmp_path / "cert.pem"
    cert.write_bytes(_certificate(key, ca=False))
    private = tmp_path / "key.pem"
    private.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.BestAvailableEncryption(b"temporary"),
        )
    )
    with pytest.raises(ConfigurationError, match="unencrypted"):
        tls_context(ca, cert, private)

    private.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )
    context = tls_context(ca, cert, private)
    assert context.verify_mode == ssl.CERT_REQUIRED
    assert not context.check_hostname
    assert context.verify_flags & ssl.VERIFY_X509_PARTIAL_CHAIN
    assert context.get_ca_certs(binary_form=True) == [
        ssl.PEM_cert_to_DER_cert(ca.read_text())
    ]


def test_invalid_bundle(tmp_path: Path) -> None:
    """Every block must be a CA, even when an earlier certificate was valid."""
    key = ed25519.Ed25519PrivateKey.generate()
    valid = _certificate(key, ca=True)
    ca = tmp_path / "ca.pem"
    for invalid in (b"", valid + b"garbage", valid + _certificate(key, ca=False)):
        ca.write_bytes(invalid)
        with pytest.raises(ConfigurationError, match="CA"):
            tls_context(ca, ca, ca)


def test_invalid_certificate_version(tmp_path: Path) -> None:
    """Unsupported certificate versions are credential configuration errors."""
    ca = tmp_path / "ca.pem"
    ca.write_bytes(_certificate(ed25519.Ed25519PrivateKey.generate(), ca=True))
    error = x509.InvalidVersion("unsupported version", 99)
    with (
        patch.object(x509, "load_pem_x509_certificate", side_effect=error),
        pytest.raises(ConfigurationError) as caught,
    ):
        tls_context(ca, ca, ca)
    assert caught.value.__cause__ is error


@pytest.fixture
def live_sockets(
    tmp_path: Path, send: MagicMock
) -> Iterator[tuple[ssl.SSLSocket, ssl.SSLSocket]]:
    """Exercise the Windows read path through real TLS and buffered HTTP on every OS."""
    key = ed25519.Ed25519PrivateKey.generate()
    cert = tmp_path / "cert.pem"
    # Exercise verification with the fixture issuer ahead of the TLS clock.
    issued_at = dt.datetime.now(dt.UTC) + dt.timedelta(seconds=30)
    cert.write_bytes(_certificate(key, ca=True, issued_at=issued_at))
    private = tmp_path / "key.pem"
    private.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )
    server = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    server.load_cert_chain(cert, private)
    left, right = socket.socketpair()
    left.settimeout(5)
    right.settimeout(5)
    with (
        patch.object(_tls, "WINDOWS", True),
        left,
        right,
        ThreadPoolExecutor(1) as pool,
    ):
        context = tls_context(cert, cert, private)
        accepted = pool.submit(server.wrap_socket, right, server_side=True)
        with context.wrap_socket(left) as reader, accepted.result() as peer:
            peer.sendall(
                b"HTTP/1.1 200 OK\r\n"
                b"Content-Type: application/vnd.remote-agent.output\r\n"
                b"Transfer-Encoding: chunked\r\n\r\n"
            )
            raw = http.client.HTTPResponse(reader, method="GET")
            raw.begin()
            send.return_value = HTTPResponse(
                body=raw,
                headers=HTTPHeaderDict(raw.getheaders()),
                status=200,
                original_response=raw,
                preload_content=False,
            )
            yield reader, peer


def test_windows_cancel(
    client: Client, live_sockets: tuple[ssl.SSLSocket, ssl.SSLSocket]
) -> None:
    """A pending read must wake without a heartbeat or a working shutdown."""
    reader, _ = live_sockets
    waiting = Event()

    def observe(*args: object) -> object:
        waiting.set()
        return DEFAULT

    with (
        client.processes.follow_stdout("p") as stream,
        patch.object(reader, "read", wraps=reader.read, side_effect=observe),
        ThreadPoolExecutor(1) as pool,
    ):
        pending = pool.submit(next, stream)
        assert waiting.wait(2)
        stream.cancel()
        with pytest.raises(StreamCancelledError):
            pending.result(timeout=2)
        assert reader.gettimeout() == 5


def test_windows_timeout(
    client: Client, live_sockets: tuple[ssl.SSLSocket, ssl.SSLSocket]
) -> None:
    """The original inactivity deadline still ends a silent read."""
    reader, _ = live_sockets
    reader.settimeout(0.35)
    with client.processes.follow_stdout("p") as stream:
        start = monotonic()
        with pytest.raises(AgentTimeoutError):
            next(stream)
        assert 0.3 <= monotonic() - start < 2
        assert reader.gettimeout() == 0.35
        assert _tls.live_check.get() is None


def test_windows_delayed_bytes(
    client: Client, live_sockets: tuple[ssl.SSLSocket, ssl.SSLSocket]
) -> None:
    """Several expired slices must not poison the buffered reader or ordinary reads."""
    reader, peer = live_sockets

    def delayed(*args: object) -> object:
        if read.call_count == 3:
            beat = b'{"event":"heartbeat"}\n'
            peer.sendall(f"{len(beat):x}\r\n".encode() + beat + b"\r\n")
        return DEFAULT

    with (
        client.processes.follow_stdout("p") as stream,
        patch.object(reader, "read", wraps=reader.read, side_effect=delayed) as read,
    ):
        assert next(stream) == OutputHeartbeat()
        assert reader.gettimeout() == 5
        assert _tls.live_check.get() is None
    peer.sendall(b"x")
    with patch.object(reader, "settimeout") as change:
        assert reader.recv_into(bytearray(1)) == 1
        change.assert_not_called()
