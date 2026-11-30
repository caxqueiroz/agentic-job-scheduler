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

    ``issuer``, ``audience``, ``tenant``, ``principal``, ``purpose`` and
    ``key_id`` become the ``iss``, ``aud``, ``tenant``, ``principal``,
    ``purpose`` and ``kid`` claims. ``signing_key`` names the Ed25519
    private key (PEM, not encrypted) under the worker's ``AJS_SECRETS_DIR``.
    ``lifetime`` (seconds or a timedelta) is at most 60 s. The task must
    also use ``tls``: ``sub`` is the client certificate's SPIFFE ID.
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
    if isinstance(raw, Mapping) and set(raw) == _CONFIG_KEYS:
        try:
            assertion = CallerAssertion(
                issuer=raw["iss"],
                audience=raw["aud"],
                tenant=raw["tenant"],
                principal=raw["principal"],
                purpose=raw["purpose"],
                key_id=raw["kid"],
                signing_key=raw["signing_key"],
                lifetime=raw["lifetime"],
            )
        except SpecError:
            assertion = None
    if assertion is None:
        raise AgentConfigError(task, "assertion has missing, unknown or invalid settings")
    return assertion


def _b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _json(value: Mapping[str, Any]) -> bytes:
    return json.dumps(value, separators=(",", ":"), ensure_ascii=False).encode("utf-8")


def encode_jwt(header: Mapping[str, Any], claims: Mapping[str, Any], key: Ed25519PrivateKey) -> str:
    """A compact JWS: base64url(header).base64url(claims).base64url(sig),
    with the Ed25519 signature over the first two parts."""
    signing_input = _b64(_json(header)) + "." + _b64(_json(claims))
    signature = key.sign(signing_input.encode("ascii"))
    return signing_input + "." + _b64(signature)


def _new_jti() -> str:
    return str(uuid.uuid4())


@dataclass(frozen=True)
class Signer:
    """Mints assertions. ``clock`` and ``new_jti`` are injectable for tests."""

    key: Ed25519PrivateKey = field(repr=False)
    #: iss, aud, sub, tenant, principal, purpose and kid.
    claims: Mapping[str, str] = field(repr=False)
    lifetime: int
    clock: Callable[[], float] = time.time
    new_jti: Callable[[], str] = _new_jti

    def __repr__(self) -> str:  # claims and the key stay out of reprs
        return f"Signer(lifetime={self.lifetime})"

    def token(self) -> str:
        """A fresh assertion: a new jti, iat now, exp ``lifetime`` later."""
        iat = int(self.clock())
        header = {"alg": "EdDSA", "typ": "JWT", "kid": self.claims["kid"]}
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


def _load_key(data: bytes, task: str) -> Ed25519PrivateKey:
    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

    key: object = None
    try:
        key = serialization.load_pem_private_key(data, password=None)
    except (ValueError, TypeError):
        key = None
    if not isinstance(key, Ed25519PrivateKey):
        raise AgentConfigError(
            task, "the signing key named in assertion is not an unencrypted Ed25519 PEM key"
        )
    return key


def signer(
    assertion: CallerAssertion,
    tls: ClientTLS,
    task: str,
    env: Mapping[str, str] | None = None,
) -> Signer:
    """A signer for one tool call: reads the signing key and the client
    certificate's SPIFFE ID (files are read for every call, so rotated
    secrets are picked up)."""
    if not crypto_available():
        raise AgentConfigError(task, EXTRA_HINT)
    root = clienttls.secrets_root(task, env)
    key = _load_key(
        clienttls.secret_path(assertion.signing_key, root, task, "assertion").read_bytes(), task
    )
    sub = spiffe_id(clienttls.secret_path(tls.cert, root, task).read_bytes(), task)
    claims = {
        "iss": assertion.issuer,
        "aud": assertion.audience,
        "sub": sub,
        "tenant": assertion.tenant,
        "principal": assertion.principal,
        "purpose": assertion.purpose,
        "kid": assertion.key_id,
    }
    return Signer(key=key, claims=claims, lifetime=assertion.lifetime_seconds)
