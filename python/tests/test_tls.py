"""Verify credential isolation and validation before opening a connection."""

import datetime as dt
import ssl
from pathlib import Path
from unittest.mock import patch

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ed25519

from remote_agent import ConfigurationError
from remote_agent._tls import tls_context


def _certificate(key: ed25519.Ed25519PrivateKey, *, ca: bool) -> bytes:
    name = x509.Name([x509.NameAttribute(x509.NameOID.COMMON_NAME, "test")])
    now = dt.datetime.now(dt.UTC)
    return (
        x509.CertificateBuilder()
        .issuer_name(name)
        .subject_name(name)
        .public_key(key.public_key())
        .serial_number(1)
        .not_valid_before(now)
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
