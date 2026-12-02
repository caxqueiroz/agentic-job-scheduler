"""Mutual TLS for ``tool`` tasks: a client certificate and key to present,
and the CA bundle to trust.

A tool task names the three files in its definition
(``tool_task(tls=ajs.ClientTLS(...))``); the files themselves are mounted
from secrets on the worker, under the directory ``AJS_SECRETS_DIR``. Only
the names reach the job spec, so a spec never holds key material.

A name is a relative path such as ``tool-client/tls.crt``, resolved under
``AJS_SECRETS_DIR``; a name whose file lies outside that directory, through
``..`` or a symbolic link, is refused. The files are read again for every
tool call, so rotated certificates are picked up. Errors never carry a
path or file contents.
"""

from __future__ import annotations

import os
import re
import socket
import ssl
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Final

from .errors import AgentConfigError, SpecError

SECRETS_DIR_ENV: Final = "AJS_SECRETS_DIR"
#: Longest secret name accepted.
MAX_NAME: Final = 255
_FIELDS: Final = ("cert", "key", "ca")
_OPTIONAL: Final = ("server_name",)
_NAME_RE: Final = re.compile(r"[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*")
_LABEL = r"[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?"
_DNS_RE: Final = re.compile(rf"{_LABEL}(?:\.{_LABEL})*")


def server_name_problem(name: object) -> str | None:
    """Why ``name`` is not a valid expected server name, or None."""
    if not isinstance(name, str) or len(name) > 253 or not _DNS_RE.fullmatch(name):
        return "must be a DNS name such as tool.example.test"
    return None


def name_problem(name: object) -> str | None:
    """Why ``name`` is not a valid secret name, or None."""
    if not isinstance(name, str) or not name:
        return "must be a non-empty string"
    if len(name) > MAX_NAME:
        return f"must be at most {MAX_NAME} characters"
    if not _NAME_RE.fullmatch(name):
        return "must be a relative path of letters, digits, '.', '_', '-' and '/'"
    if any(part in (".", "..") for part in name.split("/")):
        return "must not contain '.' or '..' path segments"
    return None


@dataclass(frozen=True)
class ClientTLS:
    """Files a tool task uses for mutual TLS, named relative to the
    worker's ``AJS_SECRETS_DIR``: the client certificate (PEM, optionally
    followed by its chain), its private key (PEM, not encrypted) and the CA
    bundle that signs the tool's server certificate. Only that bundle is
    trusted for the call.

    The server certificate is always verified, name included. By default
    the name is the tool URL's host; ``server_name`` names the DNS name the
    certificate must carry instead (it is also sent as SNI), for a URL whose
    host is not on the certificate."""

    cert: str
    key: str
    ca: str
    server_name: str | None = None

    def __post_init__(self) -> None:
        problems = []
        for field in _FIELDS:
            problem = name_problem(getattr(self, field))
            if problem is not None:
                problems.append(f"tls {field}: {problem}")
        if self.server_name is not None:
            problem = server_name_problem(self.server_name)
            if problem is not None:
                problems.append(f"tls server_name: {problem}")
        if problems:
            raise SpecError(problems)

    def to_config(self) -> dict[str, str]:
        out = {"cert": self.cert, "key": self.key, "ca": self.ca}
        if self.server_name is not None:
            out["server_name"] = self.server_name
        return out


def from_definition(raw: object) -> ClientTLS:
    """A ``tls`` setting given as config in a job definition; raises
    :class:`SpecError` as :class:`ClientTLS` does."""
    if not isinstance(raw, Mapping) or not set(_FIELDS) <= set(raw) <= {*_FIELDS, *_OPTIONAL}:
        raise SpecError(["tls must set cert, key and ca, and optionally server_name"])
    return ClientTLS(
        cert=raw["cert"], key=raw["key"], ca=raw["ca"], server_name=raw.get("server_name")
    )


def from_config(config: Mapping[str, object], task: str) -> ClientTLS | None:
    """The ``tls`` setting of a task's config; None when there is none.

    The config comes from the job spec, so it is checked again here.
    """
    raw = config.get("tls")
    if raw is None:
        return None
    if (
        not isinstance(raw, Mapping)
        or not set(_FIELDS) <= set(raw) <= {*_FIELDS, *_OPTIONAL}
        or any(name_problem(raw[f]) is not None for f in _FIELDS)
        or ("server_name" in raw and server_name_problem(raw["server_name"]) is not None)
    ):
        raise AgentConfigError(
            task,
            "tls must name cert, key and ca as relative secret names "
            "(and optionally a DNS server_name)",
        )
    server_name = raw.get("server_name")
    return ClientTLS(
        str(raw["cert"]),
        str(raw["key"]),
        str(raw["ca"]),
        server_name=str(server_name) if server_name is not None else None,
    )


def secrets_root(task: str, env: Mapping[str, str] | None = None) -> Path:
    """The resolved ``AJS_SECRETS_DIR``."""
    env = os.environ if env is None else env
    root_name = env.get(SECRETS_DIR_ENV)
    root: Path | None = None
    if root_name:
        try:
            root = Path(root_name).resolve(strict=True)
            # is_dir re-raises a stat error other than "not found" (e.g.
            # PermissionError, with the path), so it stays in the try.
            if not root.is_dir():
                root = None
        except (OSError, RuntimeError):
            root = None
    if root is None:
        raise AgentConfigError(
            task, "tls needs AJS_SECRETS_DIR set to an existing directory"
        ) from None
    return root


def secret_path(name: str, root: Path, task: str, credential: str, setting: str = "tls") -> Path:
    """The file a secret name stands for. It must exist under ``root``
    once symbolic links are followed. ``credential`` (a fixed description
    such as "client certificate", never the name or a path) says in an
    error which file failed. Every error is raised outside an ``except``
    block, so no OS error (and no path) is its cause or context."""
    path: Path | None = None
    unreadable = False
    try:
        path = (root / name).resolve(strict=True)
        # is_file re-raises a stat error other than "not found" (e.g.
        # PermissionError, with the path), so it stays in the try.
        if not path.is_file():
            path = None
    except (FileNotFoundError, NotADirectoryError, RuntimeError):
        path = None
    except OSError:
        path, unreadable = None, True
    if unreadable:
        raise AgentConfigError(
            task, f"the {credential} named in {setting} cannot be read"
        ) from None
    if path is None:
        raise AgentConfigError(
            task, f"the {credential} named in {setting} is missing from AJS_SECRETS_DIR"
        ) from None
    if not path.is_relative_to(root):
        raise AgentConfigError(
            task, f"the {credential} named in {setting} lies outside AJS_SECRETS_DIR"
        ) from None
    return path


def read_secret(name: str, root: Path, task: str, credential: str, setting: str = "tls") -> bytes:
    """The contents of the file a secret name stands for. A file that cannot
    be read (gone since it was resolved, not readable, a read error) is an
    :class:`AgentConfigError` that names the credential but no path. It is
    raised ``from None`` outside the ``except`` block, so the OS error and
    its path are neither its cause nor its context."""
    path = secret_path(name, root, task, credential, setting)
    data: bytes | None = None
    try:
        data = path.read_bytes()
    except OSError:
        data = None
    if data is None:
        raise AgentConfigError(
            task, f"the {credential} named in {setting} cannot be read"
        ) from None
    return data


def _no_password() -> bytes:
    # Without a callback OpenSSL would prompt on the terminal for the
    # password of an encrypted key and block the worker.
    return b""


class _ToolContext(ssl.SSLContext):
    """A client context that checks the server certificate against
    ``expected_name`` when one is set, instead of the URL's host. Only the
    name changes: the certificate is still verified against the CA bundle,
    and its name is still checked."""

    expected_name: str | None = None

    def wrap_socket(
        self,
        sock: socket.socket,
        server_side: bool = False,
        do_handshake_on_connect: bool = True,
        suppress_ragged_eofs: bool = True,
        server_hostname: str | bytes | None = None,
        session: ssl.SSLSession | None = None,
    ) -> ssl.SSLSocket:
        return super().wrap_socket(
            sock,
            server_side=server_side,
            do_handshake_on_connect=do_handshake_on_connect,
            suppress_ragged_eofs=suppress_ragged_eofs,
            server_hostname=self.expected_name or server_hostname,
            session=session,
        )


def ssl_context(tls: ClientTLS, task: str, env: Mapping[str, str] | None = None) -> ssl.SSLContext:
    """A TLS context that presents the client certificate and trusts only
    the CA bundle. Raises :class:`AgentConfigError` when a file is missing,
    outside ``AJS_SECRETS_DIR`` or cannot be loaded."""
    root = secrets_root(task, env)
    cert = secret_path(tls.cert, root, task, "client certificate")
    key = secret_path(tls.key, root, task, "client key")
    ca = secret_path(tls.ca, root, task, "CA bundle")
    ctx: _ToolContext | None = None
    try:
        # As ssl.create_default_context does for a client, with only the
        # bundle trusted.
        ctx = _ToolContext(ssl.PROTOCOL_TLS_CLIENT)
        ctx.verify_mode = ssl.CERT_REQUIRED
        ctx.check_hostname = True
        ctx.load_verify_locations(cafile=str(ca))
        # Whatever stricter checks this Python's default client context
        # applies (3.13 adds VERIFY_X509_STRICT, for example).
        ctx.verify_flags = ssl.create_default_context(cafile=str(ca)).verify_flags
        ctx.load_cert_chain(certfile=str(cert), keyfile=str(key), password=_no_password)
        ctx.expected_name = tls.server_name
    except (ssl.SSLError, OSError, ValueError):
        ctx = None
    if ctx is None:
        raise AgentConfigError(
            task, "the client certificate, key or CA bundle named in tls cannot be loaded"
        )
    return ctx
