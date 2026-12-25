"""Load only the assigned agent CAs and client credentials."""

import re
import ssl
from pathlib import Path

from cryptography import x509
from cryptography.exceptions import UnsupportedAlgorithm

from .errors import ConfigurationError

_CERTIFICATE = re.compile(
    rb"-----BEGIN CERTIFICATE-----\s+[a-zA-Z0-9+/=\s]+-----END CERTIFICATE-----"
)


def _reject_password() -> str:
    # Without a callback OpenSSL may prompt the worker's controlling terminal.
    raise ConfigurationError("client key must be unencrypted")


def tls_context(ca: Path, cert: Path, key: Path) -> ssl.SSLContext:
    """Trust only the supplied CA bundle, including trusted intermediates."""
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = False  # The controller owns target assignment (ADR 0008).
    context.verify_flags |= ssl.VERIFY_X509_PARTIAL_CHAIN
    try:
        bundle = ca.read_bytes()
        # Both PEM readers can silently skip garbage between valid blocks.
        blocks = _CERTIFICATE.findall(bundle)
        if not blocks or _CERTIFICATE.sub(b"", bundle).strip():
            raise ConfigurationError("expected only PEM blocks in agent CA bundle")
        for block in blocks:
            certificate = x509.load_pem_x509_certificate(block)
            constraints = certificate.extensions.get_extension_for_class(
                x509.BasicConstraints
            )
            if not constraints.value.ca:
                raise ConfigurationError("agent CA bundle contains a non-CA")
        context.load_verify_locations(cadata=b"\n".join(blocks).decode("ascii"))
    except (
        OSError,
        ValueError,
        x509.InvalidVersion,
        x509.ExtensionNotFound,
        x509.DuplicateExtension,
        UnsupportedAlgorithm,
    ) as exc:
        raise ConfigurationError("invalid agent CA bundle") from exc
    try:
        context.load_cert_chain(cert, key, password=_reject_password)
    except (OSError, ValueError) as exc:
        raise ConfigurationError("invalid client certificate or private key") from exc
    return context
