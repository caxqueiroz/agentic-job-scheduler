"""Throwaway certificates for mutual TLS tests: a CA, server certificates
for 127.0.0.1 and client certificates with SPIFFE IDs.

Everything is synthetic and made fresh for each test run; no key here
protects anything. Keys are P-256, so generating them is fast.
"""

from __future__ import annotations

import datetime
import ipaddress
import ssl
from dataclasses import dataclass
from pathlib import Path

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID

_DAY = datetime.timedelta(days=1)


def _name(common_name: str) -> x509.Name:
    return x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, common_name)])


def _key_usage(*, ca: bool) -> x509.KeyUsage:
    return x509.KeyUsage(
        digital_signature=True,
        content_commitment=False,
        key_encipherment=False,
        data_encipherment=False,
        key_agreement=False,
        key_cert_sign=ca,
        crl_sign=ca,
        encipher_only=False,
        decipher_only=False,
    )


@dataclass(frozen=True)
class Issued:
    cert_pem: bytes
    key_pem: bytes

    def write(self, cert: Path, key: Path) -> None:
        for path, data in ((cert, self.cert_pem), (key, self.key_pem)):
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)


class CA:
    """A self-signed test CA that issues server and client certificates."""

    def __init__(self, common_name: str = "synthetic test CA") -> None:
        self.key = ec.generate_private_key(ec.SECP256R1())
        now = datetime.datetime.now(datetime.UTC)
        self.ski = x509.SubjectKeyIdentifier.from_public_key(self.key.public_key())
        self.cert = (
            x509.CertificateBuilder()
            .subject_name(_name(common_name))
            .issuer_name(_name(common_name))
            .public_key(self.key.public_key())
            .serial_number(x509.random_serial_number())
            .not_valid_before(now - _DAY)
            .not_valid_after(now + _DAY)
            .add_extension(x509.BasicConstraints(ca=True, path_length=None), critical=True)
            .add_extension(_key_usage(ca=True), critical=True)
            .add_extension(self.ski, critical=False)
            .sign(self.key, hashes.SHA256())
        )
        self.pem = self.cert.public_bytes(serialization.Encoding.PEM)

    def _issue(
        self,
        common_name: str,
        sans: list[x509.GeneralName],
        usage: x509.ObjectIdentifier,
        password: bytes | None,
    ) -> Issued:
        key = ec.generate_private_key(ec.SECP256R1())
        now = datetime.datetime.now(datetime.UTC)
        cert = (
            x509.CertificateBuilder()
            .subject_name(_name(common_name))
            .issuer_name(self.cert.subject)
            .public_key(key.public_key())
            .serial_number(x509.random_serial_number())
            .not_valid_before(now - _DAY)
            .not_valid_after(now + _DAY)
            .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
            .add_extension(_key_usage(ca=False), critical=True)
            .add_extension(x509.ExtendedKeyUsage([usage]), critical=False)
            .add_extension(x509.SubjectAlternativeName(sans), critical=False)
            .add_extension(
                x509.SubjectKeyIdentifier.from_public_key(key.public_key()), critical=False
            )
            .add_extension(
                x509.AuthorityKeyIdentifier.from_issuer_subject_key_identifier(self.ski),
                critical=False,
            )
            .sign(self.key, hashes.SHA256())
        )
        encryption: serialization.KeySerializationEncryption = serialization.NoEncryption()
        if password is not None:
            encryption = serialization.BestAvailableEncryption(password)
        key_pem = key.private_bytes(
            serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, encryption
        )
        return Issued(cert.public_bytes(serialization.Encoding.PEM), key_pem)

    def server(self, dns_names: tuple[str, ...] = ("localhost",), ip: bool = True) -> Issued:
        """A server certificate for ``dns_names`` and, with ``ip``, 127.0.0.1."""
        sans: list[x509.GeneralName] = [x509.DNSName(n) for n in dns_names]
        if ip:
            sans.append(x509.IPAddress(ipaddress.ip_address("127.0.0.1")))
        return self._issue(dns_names[0], sans, ExtendedKeyUsageOID.SERVER_AUTH, None)

    def client(self, spiffe_id: str, password: bytes | None = None) -> Issued:
        """A client certificate whose only SAN is the SPIFFE ID."""
        sans: list[x509.GeneralName] = [x509.UniformResourceIdentifier(spiffe_id)]
        return self._issue("workload", sans, ExtendedKeyUsageOID.CLIENT_AUTH, password)


def server_context(ca: CA, server: Issued, directory: Path) -> ssl.SSLContext:
    """A server context that presents ``server`` and requires a client
    certificate signed by ``ca``."""
    cert, key, ca_file = directory / "server.crt", directory / "server.key", directory / "ca.crt"
    server.write(cert, key)
    ca_file.write_bytes(ca.pem)
    ctx = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH, cafile=str(ca_file))
    ctx.load_cert_chain(str(cert), str(key))
    ctx.verify_mode = ssl.CERT_REQUIRED
    return ctx
