"""Signed caller assertions for ``tool`` tasks: a fresh Ed25519 JWT on every
request, sent as ``Authorization: Bearer``.

A tool task declares the claim values in its definition
(``tool_task(tls=..., assertion=ajs.CallerAssertion(...))``). ``sub`` is not
configured: it is the SPIFFE ID in the client certificate named by ``tls``,
so the assertion and the TLS identity always agree. The signing key is a
file mounted from a secret under ``AJS_SECRETS_DIR``, like the TLS files.

Each request of a call (one for an http tool, three for an MCP tool) gets
its own token with a new ``jti``, ``iat`` now and ``exp`` at most 60 s
later; tokens are never re-sent (redirects are refused). Tokens, keys and
claim values are never logged or put in errors.

The token follows the service-auth v1 contract, whose vectors the tests
check byte for byte: header ``{"alg":"EdDSA","kid":...,"typ":"JWT"}``,
claims ``iss``, ``aud``, ``sub``, ``tenant``, ``principal``, ``purpose``,
``jti``, ``iat`` and ``exp`` (the key id travels in the header only), both
as compact JSON with sorted keys, base64url without padding.

Signing needs the ``serviceauth`` extra (``pip install 'ajs[serviceauth]'``,
which brings ``cryptography``). Without it, defining a job that uses an
assertion fails with :class:`~ajs.errors.SpecError`.
"""

from __future__ import annotations

import base64
import json
import time
import uuid
from collections.abc import Callable, Mapping
from dataclasses import dataclass, field
from datetime import timedelta
from typing import TYPE_CHECKING, Any, Final

from . import clienttls
from .clienttls import ClientTLS
from .errors import AgentConfigError, SpecError

if TYPE_CHECKING:
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

#: Longest lifetime of one assertion, in seconds.
MAX_LIFETIME: Final = 60
#: Longest claim value accepted.
MAX_CLAIM: Final = 512
EXTRA_HINT: Final = (
    "signed caller assertions need the serviceauth extra: pip install 'ajs[serviceauth]'"
)
#: Claim values a tool task configures, by config key.
_CLAIMS: Final = ("iss", "aud", "tenant", "principal", "purpose", "kid")
_CONFIG_KEYS: Final = frozenset((*_CLAIMS, "signing_key", "lifetime"))


def crypto_available() -> bool:
    """Whether the ``serviceauth`` extra (``cryptography``) is installed."""
    try:
        import cryptography.hazmat.primitives.asymmetric.ed25519
        import cryptography.x509  # noqa: F401
    except ImportError:
        return False
    return True


def _lifetime_seconds(value: object) -> int | None:
    if isinstance(value, timedelta):
        seconds = value.total_seconds()
        return int(seconds) if seconds == int(seconds) else None
    if isinstance(value, int) and not isinstance(value, bool):
        return value
    return None


@dataclass(frozen=True)
class CallerAssertion:
    """Claims of the caller assertion a tool task signs for every request.

    ``issuer``, ``audience``, ``tenant``, ``principal`` and ``purpose``
    become the ``iss``, ``aud``, ``tenant``, ``principal`` and ``purpose``
    claims; ``key_id`` is the ``kid`` of the token's header.
    ``signing_key`` names the Ed25519 private key under the worker's
    ``AJS_SECRETS_DIR``: unencrypted PEM, or base64 of the raw 32- or
    64-byte key. ``lifetime`` (seconds or a timedelta) is at most 60 s. The
    task must also use ``tls``: ``sub`` is the client certificate's SPIFFE ID.
    """

    issuer: str
    audience: str
    tenant: str
    principal: str
    purpose: str
    key_id: str
    signing_key: str
    lifetime: int | timedelta = MAX_LIFETIME

    def __post_init__(self) -> None:
        problems = []
        values = {
            "issuer": self.issuer,
            "audience": self.audience,
            "tenant": self.tenant,
            "principal": self.principal,
            "purpose": self.purpose,
            "key_id": self.key_id,
        }
        for name, value in values.items():
            if not isinstance(value, str) or not value or len(value) > MAX_CLAIM:
                problems.append(
                    f"assertion {name}: must be a string of 1 to {MAX_CLAIM} characters"
                )
        key_problem = clienttls.name_problem(self.signing_key)
        if key_problem is not None:
            problems.append(f"assertion signing_key: {key_problem}")
        seconds = _lifetime_seconds(self.lifetime)
        if seconds is None or not 0 < seconds <= MAX_LIFETIME:
            problems.append(f"assertion lifetime: must be 1 to {MAX_LIFETIME} whole seconds")
        if problems:
            raise SpecError(problems)
        if not crypto_available():
            raise SpecError([EXTRA_HINT])

    @property
    def lifetime_seconds(self) -> int:
        seconds = _lifetime_seconds(self.lifetime)
        assert seconds is not None  # checked in __post_init__
        return seconds

    def to_config(self) -> dict[str, object]:
        return {
            "iss": self.issuer,
            "aud": self.audience,
            "tenant": self.tenant,
            "principal": self.principal,
            "purpose": self.purpose,
            "kid": self.key_id,
            "signing_key": self.signing_key,
            "lifetime": self.lifetime_seconds,
        }


def from_config(config: Mapping[str, object], task: str) -> CallerAssertion | None:
    """The ``assertion`` setting of a task's config; None when there is none.
    The config comes from the job spec, so it is checked again here."""
    raw = config.get("assertion")
    if raw is None:
        return None
    if not crypto_available():
        raise AgentConfigError(task, EXTRA_HINT)
    assertion: CallerAssertion | None = None
    try:
        assertion = from_definition(raw)
    except SpecError:
        assertion = None
    if assertion is None:
        raise AgentConfigError(task, "assertion has missing, unknown or invalid settings")
    return assertion


def from_definition(raw: object) -> CallerAssertion:
    """An ``assertion`` setting given as config in a job definition; raises
    :class:`SpecError` as :class:`CallerAssertion` does, the missing extra
    included."""
    if not isinstance(raw, Mapping) or set(raw) != _CONFIG_KEYS:
        raise SpecError([f"assertion must set exactly {', '.join(sorted(_CONFIG_KEYS))}"])
    return CallerAssertion(
        issuer=raw["iss"],
        audience=raw["aud"],
        tenant=raw["tenant"],
        principal=raw["principal"],
        purpose=raw["purpose"],
        key_id=raw["kid"],
        signing_key=raw["signing_key"],
        lifetime=raw["lifetime"],
    )


def _b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _json(value: Mapping[str, Any]) -> bytes:
    # The contract's form: compact, keys sorted (as Go's encoding/json writes
    # a map), UTF-8.
    return json.dumps(value, separators=(",", ":"), sort_keys=True, ensure_ascii=False).encode(
        "utf-8"
    )


def encode_jwt(header: Mapping[str, Any], claims: Mapping[str, Any], key: Ed25519PrivateKey) -> str:
    """A compact JWS: base64url(header).base64url(claims).base64url(sig),
    unpadded, with the Ed25519 signature over the first two parts. Header and
    claims are compact JSON with sorted keys, so the same values always give
    the same token (the contract's vectors check this byte for byte)."""
    signing_input = _b64(_json(header)) + "." + _b64(_json(claims))
    signature = key.sign(signing_input.encode("ascii"))
    return signing_input + "." + _b64(signature)


def _new_jti() -> str:
    return str(uuid.uuid4())


@dataclass(frozen=True)
class Signer:
    """Mints assertions. ``clock`` and ``new_jti`` are injectable for tests."""

    key: Ed25519PrivateKey = field(repr=False)
    #: The key's id, sent in the JOSE header.
    kid: str = field(repr=False)
    #: iss, aud, sub, tenant, principal and purpose.
    claims: Mapping[str, str] = field(repr=False)
    lifetime: int
    clock: Callable[[], float] = time.time
    new_jti: Callable[[], str] = _new_jti

    def __repr__(self) -> str:  # claims and the key stay out of reprs
        return f"Signer(lifetime={self.lifetime})"

    def token(self) -> str:
        """A fresh assertion: a new jti, iat now (whole seconds) and exp
        ``lifetime`` later."""
        iat = int(self.clock())
        header = {"alg": "EdDSA", "kid": self.kid, "typ": "JWT"}
        body: dict[str, Any] = dict(self.claims)
        body.update(jti=self.new_jti(), iat=iat, exp=iat + self.lifetime)
        return encode_jwt(header, body, self.key)


def spiffe_id(cert_pem: bytes, task: str) -> str:
    """The SPIFFE ID of the first certificate in ``cert_pem``: its only
    ``spiffe://`` URI SAN."""
    from cryptography import x509

    ids: list[str] | None = None
    try:
        cert = x509.load_pem_x509_certificates(cert_pem)[0]
        san = cert.extensions.get_extension_for_class(x509.SubjectAlternativeName).value
        uris = san.get_values_for_type(x509.UniformResourceIdentifier)
        ids = [u for u in uris if u.startswith("spiffe://")]
    except (ValueError, IndexError, x509.ExtensionNotFound):
        ids = None
    if not ids or len(ids) != 1:
        raise AgentConfigError(
            task, "the client certificate named in tls must carry exactly one SPIFFE ID"
        )
    return ids[0]


def load_signing_key(data: bytes, task: str) -> Ed25519PrivateKey:
    """An Ed25519 private key from a secret file: unencrypted PEM (PKCS#8),
    or base64 of the raw key, either the 32-byte seed or the 64-byte seed
    followed by its public key (Go's ``ed25519.PrivateKey`` form, which the
    service-auth contract uses)."""
    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

    key: object = None
    if data.lstrip().startswith(b"-----BEGIN"):
        try:
            key = serialization.load_pem_private_key(data, password=None)
        except (ValueError, TypeError):
            key = None
    else:
        key = _raw_key(data)
    if not isinstance(key, Ed25519PrivateKey):
        raise AgentConfigError(
            task,
            "the signing key named in assertion is not an unencrypted Ed25519 key "
            "(PEM, or base64 of the raw 32- or 64-byte key)",
        )
    return key


def _raw_key(data: bytes) -> object:
    import binascii

    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

    raw = b""
    try:
        raw = base64.b64decode(b"".join(data.split()), validate=True)
    except (binascii.Error, ValueError):
        return None
    if len(raw) not in (32, 64):
        return None
    key = Ed25519PrivateKey.from_private_bytes(raw[:32])
    if len(raw) == 64:
        public = key.public_key().public_bytes(
            serialization.Encoding.Raw, serialization.PublicFormat.Raw
        )
        if public != raw[32:]:
            return None  # the public half does not belong to the seed
    return key


def signer(
    assertion: CallerAssertion,
    tls: ClientTLS,
    task: str,
    env: Mapping[str, str] | None = None,
) -> Signer:
    """A signer for one tool call: reads the signing key and the client
    certificate's SPIFFE ID (files are read for every call, so rotated
    secrets are picked up). A file that cannot be read is an
    :class:`AgentConfigError` that names no path."""
    if not crypto_available():
        raise AgentConfigError(task, EXTRA_HINT)
    root = clienttls.secrets_root(task, env)
    key = load_signing_key(
        clienttls.read_secret(assertion.signing_key, root, task, "signing key", "assertion"), task
    )
    sub = spiffe_id(clienttls.read_secret(tls.cert, root, task, "client certificate"), task)
    claims = {
        "iss": assertion.issuer,
        "aud": assertion.audience,
        "sub": sub,
        "tenant": assertion.tenant,
        "principal": assertion.principal,
        "purpose": assertion.purpose,
    }
    return Signer(key=key, kid=assertion.key_id, claims=claims, lifetime=assertion.lifetime_seconds)
