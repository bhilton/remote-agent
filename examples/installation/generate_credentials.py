"""Generate private, one-day credentials for a local installation check."""

import argparse
import os
from datetime import UTC, datetime, timedelta
from ipaddress import IPv4Address
from pathlib import Path

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID


def _write(path: Path, data: bytes) -> None:
    # A chmod after creation could briefly expose the key.
    with os.fdopen(
        os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "wb"
    ) as f:
        f.write(data)


def _issue(owner: Path, peer: Path, role: str, usage: x509.ObjectIdentifier) -> None:
    # Each peer trusts only the issuer for the opposite role. Never save its key.
    issuer = ec.generate_private_key(ec.SECP256R1())
    key = ec.generate_private_key(ec.SECP256R1())
    issuer_name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, f"{role} CA")])
    now = datetime.now(UTC)

    def certificate(
        subject: x509.Name, private_key: ec.EllipticCurvePrivateKey, *, ca: bool
    ) -> x509.CertificateBuilder:
        public = private_key.public_key()
        return (
            x509.CertificateBuilder()
            .issuer_name(issuer_name)
            .subject_name(subject)
            .serial_number(x509.random_serial_number())
            .public_key(public)
            .not_valid_before(now)
            .not_valid_after(now + timedelta(days=1))
            .add_extension(
                x509.BasicConstraints(ca=ca, path_length=0 if ca else None),
                critical=True,
            )
            .add_extension(
                x509.KeyUsage(
                    digital_signature=not ca,
                    content_commitment=False,
                    key_encipherment=False,
                    data_encipherment=False,
                    key_agreement=False,
                    key_cert_sign=ca,
                    crl_sign=ca,
                    encipher_only=False,
                    decipher_only=False,
                ),
                critical=True,
            )
            .add_extension(
                x509.SubjectKeyIdentifier.from_public_key(public), critical=False
            )
            .add_extension(
                x509.AuthorityKeyIdentifier.from_issuer_public_key(issuer.public_key()),
                critical=False,
            )
        )

    root = certificate(issuer_name, issuer, ca=True).sign(issuer, hashes.SHA256())
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, role)])
    leaf = certificate(name, key, ca=False).add_extension(
        x509.ExtendedKeyUsage([usage]), critical=False
    )
    if usage == ExtendedKeyUsageOID.SERVER_AUTH:
        leaf = leaf.add_extension(
            x509.SubjectAlternativeName([x509.IPAddress(IPv4Address("127.0.0.1"))]),
            critical=False,
        )
    pem = serialization.Encoding.PEM
    _write(peer / f"{role}-ca.crt", root.public_bytes(pem))
    _write(owner / f"{role}.crt", leaf.sign(issuer, hashes.SHA256()).public_bytes(pem))
    _write(
        owner / f"{role}.key",
        key.private_bytes(
            pem, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()
        ),
    )


def main() -> None:
    """Create a new directory so a second run cannot replace live credentials."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path)
    destination = parser.parse_args().destination
    try:
        destination.mkdir(mode=0o700)
    except FileExistsError:
        parser.error(f"{destination} already exists, choose a fresh directory")
    agent = destination / "agent"
    controller = destination / "controller"
    agent.mkdir(mode=0o700)
    controller.mkdir(mode=0o700)
    _issue(agent, controller, "agent", ExtendedKeyUsageOID.SERVER_AUTH)
    _issue(controller, agent, "client", ExtendedKeyUsageOID.CLIENT_AUTH)
    print(f"Created evaluation credentials in {destination} valid for 24 hours")


if __name__ == "__main__":
    main()
