"""A synthetic OpenID Connect provider for local compose and end-to-end tests.
Standard library + openssl CLI only. Synthetic data only.

    python3 -I deploy/fake_oidc.py   # listens on 0.0.0.0:$PORT (8097)

Endpoints:
- GET  /.well-known/openid-configuration
- GET  /jwks
- GET  /authorize   (auto-approves and redirects with an auth code)
- POST /token       (verifies PKCE S256 and returns an RS256 signed id_token)
- GET  /healthz
"""

from __future__ import annotations

import base64
import hashlib
import json
import os
import secrets
import subprocess
import sys
import tempfile
import threading
import time
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlencode, urlparse

MAX_BODY = 64 * 1024


def _b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


class RSASigner:
    """Generates an ephemeral 2048-bit RSA key via openssl and signs RS256 JWTs."""

    def __init__(self) -> None:
        self._dir = tempfile.TemporaryDirectory(prefix="ajs-fake-oidc-")
        self._key_path = Path(self._dir.name) / "key.pem"
        self.kid = "fake-oidc-key-1"
        subprocess.run(
            ["openssl", "genrsa", "-out", str(self._key_path), "2048"],
            check=True,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        mod_out = subprocess.check_output(
            ["openssl", "rsa", "-in", str(self._key_path), "-modulus", "-noout"],
            stderr=subprocess.DEVNULL,
            text=True,
        ).strip()
        hex_mod = mod_out.split("=", 1)[1]
        self._n = _b64url(bytes.fromhex(hex_mod))
        self._e = _b64url((65537).to_bytes(3, "big"))

    def jwks(self) -> dict[str, Any]:
        return {
            "keys": [
                {
                    "kty": "RSA",
                    "kid": self.kid,
                    "use": "sig",
                    "alg": "RS256",
                    "n": self._n,
                    "e": self._e,
                }
            ]
        }

    def sign(self, claims: dict[str, Any]) -> str:
        header = {"alg": "RS256", "kid": self.kid, "typ": "JWT"}
        hdr_b64 = _b64url(json.dumps(header).encode())
        claims_b64 = _b64url(json.dumps(claims).encode())
        signing_input = f"{hdr_b64}.{claims_b64}"
        sig = subprocess.check_output(
            ["openssl", "dgst", "-sha256", "-sign", str(self._key_path)],
            input=signing_input.encode("ascii"),
            stderr=subprocess.DEVNULL,
        )
        return f"{signing_input}.{_b64url(sig)}"


class CodeStore:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._codes: dict[str, dict[str, Any]] = {}

    def issue(self, data: dict[str, Any]) -> str:
        code = secrets.token_urlsafe(24)
        with self._lock:
            self._codes[code] = data
        return code

    def consume(self, code: str) -> dict[str, Any] | None:
        with self._lock:
            return self._codes.pop(code, None)


def make_handler(
    issuer: str,
    browser_issuer: str,
    signer: RSASigner,
    codes: CodeStore,
    default_user: dict[str, Any],
) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        def _reply_json(self, status: int, body: dict[str, Any]) -> None:
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self) -> None:
            parsed = urlparse(self.path)
            if parsed.path == "/healthz":
                self.send_response(HTTPStatus.OK)
                self.end_headers()
                self.wfile.write(b"ok")
                return
            if parsed.path == "/.well-known/openid-configuration":
                self._reply_json(
                    HTTPStatus.OK,
                    {
                        "issuer": issuer,
                        "authorization_endpoint": f"{browser_issuer}/authorize",
                        "token_endpoint": f"{issuer}/token",
                        "jwks_uri": f"{issuer}/jwks",
                    },
                )
                return
            if parsed.path == "/jwks":
                self._reply_json(HTTPStatus.OK, signer.jwks())
                return
            if parsed.path == "/authorize":
                q = parse_qs(parsed.query)
                redirect_uri = q.get("redirect_uri", [""])[0]
                state = q.get("state", [""])[0]
                nonce = q.get("nonce", [""])[0]
                client_id = q.get("client_id", [""])[0]
                challenge = q.get("code_challenge", [""])[0]
                email = q.get("login_hint", [default_user["email"]])[0]
                hd = q.get("hd", [default_user["hd"]])[0]
                code = codes.issue(
                    {
                        "nonce": nonce,
                        "client_id": client_id,
                        "challenge": challenge,
                        "email": email,
                        "name": default_user["name"],
                        "sub": f"fake-{email}",
                        "hd": hd,
                    }
                )
                target = f"{redirect_uri}?{urlencode({'code': code, 'state': state})}"
                self.send_response(HTTPStatus.FOUND)
                self.send_header("Location", target)
                self.end_headers()
                return
            self.send_response(HTTPStatus.NOT_FOUND)
            self.end_headers()

        def do_POST(self) -> None:
            parsed = urlparse(self.path)
            length = int(self.headers.get("Content-Length") or 0)
            if parsed.path != "/token" or length > MAX_BODY:
                self.send_response(HTTPStatus.NOT_FOUND)
                self.end_headers()
                return
            raw = self.rfile.read(length).decode("utf-8", errors="replace")
            form = parse_qs(raw)
            code = form.get("code", [""])[0]
            verifier = form.get("code_verifier", [""])[0]
            entry = codes.consume(code)
            if entry is None:
                self._reply_json(HTTPStatus.BAD_REQUEST, {"error": "invalid_grant"})
                return
            if entry["challenge"]:
                got = _b64url(hashlib.sha256(verifier.encode("ascii")).digest())
                if got != entry["challenge"]:
                    self._reply_json(HTTPStatus.BAD_REQUEST, {"error": "invalid_grant"})
                    return
            now = int(time.time())
            id_token = signer.sign(
                {
                    "iss": issuer,
                    "aud": entry["client_id"],
                    "sub": entry["sub"],
                    "email": entry["email"],
                    "email_verified": True,
                    "name": entry["name"],
                    "hd": entry["hd"],
                    "nonce": entry["nonce"],
                    "iat": now,
                    "exp": now + 300,
                }
            )
            self._reply_json(
                HTTPStatus.OK,
                {"access_token": "fake-access-token", "token_type": "Bearer", "id_token": id_token},
            )

        def log_message(self, format: str, *args: Any) -> None:
            return

    return Handler


def main() -> int:
    port = int(os.environ.get("PORT", "8097"))
    issuer = os.environ.get("FAKE_OIDC_ISSUER", f"http://fake-oidc:{port}").rstrip("/")
    browser_issuer = os.environ.get("FAKE_OIDC_BROWSER_ISSUER", f"http://127.0.0.1:{port}").rstrip(
        "/"
    )
    default_user = {
        "email": os.environ.get("FAKE_OIDC_EMAIL", "alice@example.test"),
        "name": os.environ.get("FAKE_OIDC_NAME", "Alice Example"),
        "hd": os.environ.get("FAKE_OIDC_HD", "example.test"),
    }
    signer = RSASigner()
    handler = make_handler(issuer, browser_issuer, signer, CodeStore(), default_user)
    server = ThreadingHTTPServer(("0.0.0.0", port), handler)
    print(f"fake oidc listening on :{port}", file=sys.stderr, flush=True)
    server.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
