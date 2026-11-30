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
_NAME_RE: Final = re.compile(r"[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*")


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
    trusted for the call."""

    cert: str
    key: str
    ca: str

    def __post_init__(self) -> None:
        problems = []
        for field in _FIELDS:
            problem = name_problem(getattr(self, field))
            if problem is not None:
                problems.append(f"tls {field}: {problem}")
        if problems:
            raise SpecError(problems)

    def to_config(self) -> dict[str, str]:
        return {"cert": self.cert, "key": self.key, "ca": self.ca}


def from_config(config: Mapping[str, object], task: str) -> ClientTLS | None:
    """The ``tls`` setting of a task's config; None when there is none.

    The config comes from the job spec, so it is checked again here.
    """
    raw = config.get("tls")
    if raw is None:
        return None
    if (
        not isinstance(raw, Mapping)
        or set(raw) != set(_FIELDS)
        or any(name_problem(raw[f]) is not None for f in _FIELDS)
    ):
        raise AgentConfigError(task, "tls must name cert, key and ca as relative secret names")
    return ClientTLS(str(raw["cert"]), str(raw["key"]), str(raw["ca"]))


def secrets_root(task: str, env: Mapping[str, str] | None = None) -> Path:
    """The resolved ``AJS_SECRETS_DIR``."""
    env = os.environ if env is None else env
    root_name = env.get(SECRETS_DIR_ENV)
    root: Path | None = None
    if root_name:
        try:
            root = Path(root_name).resolve(strict=True)
        except (OSError, RuntimeError):
            root = None
    if root is None or not root.is_dir():
        raise AgentConfigError(task, "tls needs AJS_SECRETS_DIR set to an existing directory")
    return root


def secret_path(name: str, root: Path, task: str, setting: str = "tls") -> Path:
    """The file a secret name stands for. It must exist under ``root``
    once symbolic links are followed."""
    path: Path | None = None
    try:
        path = (root / name).resolve(strict=True)
    except (OSError, RuntimeError):
        path = None
    if path is None or not path.is_file():
        raise AgentConfigError(task, f"a file named in {setting} is missing from AJS_SECRETS_DIR")
    if not path.is_relative_to(root):
        raise AgentConfigError(task, f"a file named in {setting} lies outside AJS_SECRETS_DIR")
    return path


def _no_password() -> bytes:
    # Without a callback OpenSSL would prompt on the terminal for the
    # password of an encrypted key and block the worker.
    return b""


def ssl_context(tls: ClientTLS, task: str, env: Mapping[str, str] | None = None) -> ssl.SSLContext:
    """A TLS context that presents the client certificate and trusts only
    the CA bundle. Raises :class:`AgentConfigError` when a file is missing,
    outside ``AJS_SECRETS_DIR`` or cannot be loaded."""
    root = secrets_root(task, env)
    cert, key, ca = (secret_path(n, root, task) for n in (tls.cert, tls.key, tls.ca))
    ctx: ssl.SSLContext | None = None
    try:
        ctx = ssl.create_default_context(cafile=str(ca))
        ctx.load_cert_chain(certfile=str(cert), keyfile=str(key), password=_no_password)
    except (ssl.SSLError, OSError, ValueError):
        ctx = None
    if ctx is None:
        raise AgentConfigError(
            task, "the client certificate, key or CA bundle named in tls cannot be loaded"
        )
    return ctx
