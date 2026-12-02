"""The service-auth v1 contract that tool tasks' caller assertions follow.

``contracts/serviceauth/v1/vectors.json`` is copied byte for byte from the
repository, path and commit named in ``SOURCE`` next to it; never edit it by
hand. Its keys are test-only.
"""

from __future__ import annotations

import base64
import hashlib
import json
from collections.abc import Mapping
from pathlib import Path
from typing import Any

import pytest
from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey

from ajs import serviceauth

CONTRACT = Path(__file__).parent / "contracts" / "serviceauth" / "v1"
#: The claims AJS signs (the key id travels in the header).
AJS_CLAIMS = {"iss", "aud", "sub", "tenant", "principal", "purpose", "jti", "iat", "exp"}


def source() -> dict[str, str]:
    out: dict[str, str] = {}
    for line in (CONTRACT / "SOURCE").read_text(encoding="utf-8").splitlines():
        key, sep, value = line.partition(":")
        if sep:
            out[key.strip()] = value.strip()
    return out


def vectors() -> dict[str, Any]:
    data: dict[str, Any] = json.loads((CONTRACT / "vectors.json").read_bytes())
    return data


def test_the_vectors_match_their_source_pin() -> None:
    pin = source()
    assert set(pin) >= {"repository", "path", "commit", "sha256"}
    assert pin["path"] == "contracts/serviceauth/v1/vectors.json"
    assert len(pin["commit"]) == 40
    digest = hashlib.sha256((CONTRACT / "vectors.json").read_bytes()).hexdigest()
    assert digest == pin["sha256"]


def test_the_vectors_are_test_only_version_1() -> None:
    data = vectors()
    assert data["version"] == 1 and data["test_only"] is True
    assert data["vectors"], "no vectors"


DATA = vectors()
VECTORS = DATA["vectors"]
NAMES = [v["name"] for v in VECTORS]


def _b64d(part: str) -> bytes:
    return base64.urlsafe_b64decode(part + "=" * (-len(part) % 4))


def private_key(issuer: str, kid: str) -> Ed25519PrivateKey:
    """The issuer's test key, loaded the way a worker loads a mounted
    signing key in the contract's raw base64 form."""
    for k in DATA["keys"]:
        if k["issuer"] == issuer and k["kid"] == kid:
            return serviceauth.load_signing_key(k["private"].encode(), "contract")
    raise KeyError((issuer, kid))


def signing_kid(issuer: str) -> str:
    kids = [k["kid"] for k in DATA["keys"] if k["issuer"] == issuer]
    assert len(kids) == 1
    return str(kids[0])


def test_raw_keys_load_with_their_public_half() -> None:
    for k in DATA["keys"]:
        key = serviceauth.load_signing_key(k["private"].encode(), "contract")
        public = Ed25519PublicKey.from_public_bytes(base64.b64decode(k["public"]))
        key_public = key.public_key()
        assert key_public == public


@pytest.mark.parametrize("vector", VECTORS, ids=NAMES)
def test_every_vector_is_signed_byte_for_byte(vector: dict[str, Any]) -> None:
    # Ed25519 is deterministic: the same header, claims and key must give
    # exactly the contract's token.
    key = private_key(vector["signing_issuer"], signing_kid(vector["signing_issuer"]))
    assert serviceauth.encode_jwt(vector["header"], vector["claims"], key) == vector["token"]


MINTABLE = [
    v
    for v in VECTORS
    if set(v["claims"]) == AJS_CLAIMS and 0 < v["claims"]["exp"] - v["claims"]["iat"] <= 60
]


@pytest.mark.parametrize("vector", MINTABLE, ids=[v["name"] for v in MINTABLE])
def test_ajs_mints_the_vector_tokens(vector: dict[str, Any]) -> None:
    # The path a tool call uses: Signer.token with the clock and jti fixed.
    claims = vector["claims"]
    signer = serviceauth.Signer(
        key=private_key(vector["signing_issuer"], signing_kid(vector["signing_issuer"])),
        kid=vector["header"]["kid"],
        claims={k: claims[k] for k in ("iss", "aud", "sub", "tenant", "principal", "purpose")},
        lifetime=claims["exp"] - claims["iat"],
        clock=lambda: float(claims["iat"]),
        new_jti=lambda: str(claims["jti"]),
    )
    assert signer.token() == vector["token"]


def test_most_vectors_are_minted_through_the_signer() -> None:
    assert len(MINTABLE) >= len(VECTORS) // 2


# ---- the contract's verification rules ---------------------------------------


class ReferenceVerifier:
    """The verification side of the contract, as its vectors define it
    (test-only): keys by issuer and kid, audience, required claims, a
    lifetime of at most 60 s, expiry, the subject equal to the peer's
    certificate name, the issuer's bound services, system principals and
    replayed jtis."""

    REQUIRED = ("iss", "aud", "sub", "tenant", "principal", "purpose", "jti", "iat", "exp")

    def __init__(self, data: Mapping[str, Any]) -> None:
        self.keys = {(k["issuer"], k["kid"]): k["public"] for k in data["keys"]}
        self.bindings: Mapping[str, list[str]] = data["bindings"]
        self.system_callers = set(data["system_callers"])
        self.seen: set[str] = set()

    @staticmethod
    def service(name: str) -> str:
        # spiffe://<trust domain>/<service>, or a DNS name.
        return name.rsplit("/", 1)[-1] if name.startswith("spiffe://") else name

    def verify(self, token: str, *, audience: str, peer_san: str, now: int) -> str | dict[str, str]:
        header_b64, claims_b64, signature = token.split(".")
        header = json.loads(_b64d(header_b64))
        claims = json.loads(_b64d(claims_b64))
        if header.get("alg") != "EdDSA" or header.get("typ") != "JWT":
            return "malformed"
        iss = claims.get("iss")
        if not any(i == iss for i, _ in self.keys):
            return "issuer"
        public = self.keys.get((iss, header.get("kid")))
        if public is None:
            return "unknown_kid"
        try:
            Ed25519PublicKey.from_public_bytes(base64.b64decode(public)).verify(
                _b64d(signature), f"{header_b64}.{claims_b64}".encode("ascii")
            )
        except InvalidSignature:
            return "signature"
        if claims.get("aud") != audience:
            return "audience"
        if any(claims.get(k) in (None, "") for k in self.REQUIRED):
            return "missing_claim"
        if claims["exp"] - claims["iat"] > 60:
            return "lifetime"
        if now >= claims["exp"]:
            return "expired"
        if claims["sub"] != peer_san:
            return "subject_mismatch"
        service = self.service(claims["sub"])
        if service not in self.bindings.get(iss, ()):
            return "issuer"
        if claims["principal"] == "system" and service not in self.system_callers:
            return "system_principal"
        if claims["jti"] in self.seen:
            return "replay"
        self.seen.add(claims["jti"])
        return {
            "Principal": claims["principal"],
            "Purpose": claims["purpose"],
            "TokenID": claims["jti"],
            "Issuer": iss,
            "Service": service,
            "TenantID": claims["tenant"],
            "ClientID": claims.get("client_id", ""),
        }


@pytest.mark.parametrize("vector", VECTORS, ids=NAMES)
def test_the_reference_verifier_reproduces_every_vector(vector: dict[str, Any]) -> None:
    v = ReferenceVerifier(DATA)
    args = {"audience": vector["audience"], "peer_san": vector["peer_san"], "now": vector["now"]}
    got = v.verify(vector["token"], **args)
    if vector["replay"]:
        got = v.verify(vector["token"], **args)
    expected = vector["expected"]
    if expected["reason"]:
        assert got == expected["reason"]
    else:
        assert got == expected["caller"]


def _accepted(issuer: str) -> dict[str, Any]:
    return next(
        v
        for v in VECTORS
        if v["signing_issuer"] == issuer
        and not v["expected"]["reason"]
        and v["peer_san"].startswith("spiffe://")
        and v["claims"]["principal"] != "system"
    )


@pytest.mark.parametrize("issuer", sorted({k["issuer"] for k in DATA["keys"]}))
def test_assertions_minted_by_ajs_pass_the_contract(issuer: str) -> None:
    accepted = _accepted(issuer)
    peer = accepted["peer_san"]
    now = 1_800_000_000
    jtis = iter(["synthetic-jti-1", "synthetic-jti-2"])
    signer = serviceauth.Signer(
        key=private_key(issuer, signing_kid(issuer)),
        kid=signing_kid(issuer),
        claims={
            "iss": issuer,
            "aud": accepted["audience"],
            "sub": peer,
            "tenant": "synthetic-tenant",
            "principal": "synthetic-person",
            "purpose": "synthetic-purpose",
        },
        lifetime=serviceauth.MAX_LIFETIME,
        clock=lambda: float(now),
        new_jti=lambda: next(jtis),
    )
    verifier = ReferenceVerifier(DATA)
    first, second = signer.token(), signer.token()
    assert first != second  # a new jti every time, so no replay
    for token, jti in ((first, "synthetic-jti-1"), (second, "synthetic-jti-2")):
        caller = verifier.verify(token, audience=accepted["audience"], peer_san=peer, now=now)
        assert caller == {
            "Principal": "synthetic-person",
            "Purpose": "synthetic-purpose",
            "TokenID": jti,
            "Issuer": issuer,
            "Service": ReferenceVerifier.service(peer),
            "TenantID": "synthetic-tenant",
            "ClientID": "",
        }
    # Re-sending a token is refused, which AJS never does.
    assert verifier.verify(first, audience=accepted["audience"], peer_san=peer, now=now) == "replay"
