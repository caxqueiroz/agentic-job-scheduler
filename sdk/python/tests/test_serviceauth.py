"""Signed caller assertions for tool tasks: a fresh Ed25519 JWT on every
request, over mutual TLS, against a local fake https server.

Keys and certificates are throwaways made for each run; claim values are
synthetic.
"""

from __future__ import annotations

import asyncio
import base64
import io
import json
import logging
import subprocess
import sys
import time
from collections.abc import Iterator
from dataclasses import dataclass
from datetime import timedelta
from pathlib import Path
from typing import Any

import pytest
from agentkit import assert_safe_exception, captured_logs, running, task_input
from cryptography import x509
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ec, ed25519
from cryptography.x509.oid import ExtendedKeyUsageOID
from fakehttp import FakeServer, Reply, Seen
from pki import CA, server_context
from temporalio.exceptions import ApplicationError
from temporalio.testing import ActivityEnvironment

import ajs
from ajs import agent, clienttls, runtime, serviceauth, tools, worker
from ajs.errors import AgentConfigError, ToolError

SPIFFE_ID = "spiffe://example.test/ns/ajs/sa/worker"
TLS = ajs.ClientTLS(cert="tool-client/tls.crt", key="tool-client/tls.key", ca="tool-ca/ca.crt")
CLAIMS = {
    "issuer": "issuer-synthetic",
    "audience": "audience-synthetic",
    "tenant": "tenant-synthetic-7",
    "principal": "principal-synthetic-3",
    "purpose": "purpose-synthetic-nightly",
    "key_id": "kid-synthetic-1",
}
SIGNER_NAME = "tool-signer/ed25519.pem"


def assertion(**over: Any) -> ajs.CallerAssertion:
    kw: dict[str, Any] = {**CLAIMS, "signing_key": SIGNER_NAME, **over}
    return ajs.CallerAssertion(**kw)


def _b64d(part: str) -> bytes:
    return base64.urlsafe_b64decode(part + "=" * (-len(part) % 4))


def verify(
    token: str, public_key: ed25519.Ed25519PublicKey
) -> tuple[dict[str, Any], dict[str, Any]]:
    """Checks the signature; returns the header and the claims."""
    header, claims, signature = token.split(".")
    public_key.verify(_b64d(signature), f"{header}.{claims}".encode("ascii"))
    return json.loads(_b64d(header)), json.loads(_b64d(claims))


def bearer(seen: Seen) -> str:
    value = seen.headers["authorization"]
    assert value.startswith("Bearer ")
    return value.removeprefix("Bearer ")


@dataclass
class Env:
    ca: CA
    root: Path
    server_dir: Path
    public_key: ed25519.Ed25519PublicKey

    def server(self, *replies: Reply, handler: Any = None) -> FakeServer:
        ctx = server_context(self.ca, self.ca.server(), self.server_dir)
        if handler is None and not replies:
            replies = (Reply(body={"ok": True}),)
        return FakeServer(*replies, handler=handler, ssl_context=ctx)

    def write_signing_key(self, key: Any, password: bytes | None = None) -> None:
        enc: serialization.KeySerializationEncryption = serialization.NoEncryption()
        if password is not None:
            enc = serialization.BestAvailableEncryption(password)
        pem = key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, enc)
        path = self.root / SIGNER_NAME
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(pem)


@pytest.fixture
def env(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Env]:
    ca = CA()
    root = tmp_path / "secrets"
    ca.client(SPIFFE_ID).write(root / "tool-client" / "tls.crt", root / "tool-client" / "tls.key")
    (root / "tool-ca").mkdir(parents=True)
    (root / "tool-ca" / "ca.crt").write_bytes(ca.pem)
    server_dir = tmp_path / "server"
    server_dir.mkdir()
    key = ed25519.Ed25519PrivateKey.generate()
    e = Env(ca, root, server_dir, key.public_key())
    e.write_signing_key(key)
    monkeypatch.setenv(clienttls.SECRETS_DIR_ENV, str(root))
    yield e
    tools.configure(None)


def http_tool(url: str, **extra: Any) -> tools.Tools:
    entry = {"http": {"url": url, "timeout": 5, **extra}, "input_schema": {"type": "object"}}
    return tools.Tools.from_mapping({"ranker.rank": entry})


def signed_task(**over: Any) -> runtime.TaskInput:
    config = {"tool": "ranker.rank", "tls": TLS.to_config(), "assertion": assertion().to_config()}
    config.update(over)
    return task_input("tool", config=config)


def call(task: runtime.TaskInput) -> Any:
    with running(task) as ctx:
        return agent.finish({"items": ["a"]}, task, ctx)


# ---- definition -------------------------------------------------------------


@ajs.tool_task(tool="ranker.rank", idempotency="idempotent", tls=TLS, assertion=assertion())
def rank(items: list[str]) -> dict[str, object]:
    return {"items": items}


def test_the_definition_holds_claims_and_names_only() -> None:
    assert rank.config == {
        "tool": "ranker.rank",
        "tls": TLS.to_config(),
        "assertion": {
            "iss": "issuer-synthetic",
            "aud": "audience-synthetic",
            "tenant": "tenant-synthetic-7",
            "principal": "principal-synthetic-3",
            "purpose": "purpose-synthetic-nightly",
            "kid": "kid-synthetic-1",
            "signing_key": SIGNER_NAME,
            "lifetime": 60,
        },
    }
    assert assertion(lifetime=timedelta(seconds=30)).to_config()["lifetime"] == 30
    assert serviceauth.from_config(rank.config, "t") == assertion()


@pytest.mark.parametrize(
    "over",
    [
        {"issuer": ""},
        {"tenant": "x" * 513},
        {"purpose": 7},
        {"lifetime": 61},
        {"lifetime": 0},
        {"lifetime": True},
        {"lifetime": timedelta(seconds=1.5)},
        {"signing_key": "../signer.pem"},
        {"signing_key": "/etc/signer.pem"},
    ],
)
def test_invalid_assertions_are_refused_when_defined(over: dict[str, Any]) -> None:
    with pytest.raises(ajs.SpecError, match="assertion"):
        assertion(**over)


def test_an_assertion_needs_tls() -> None:
    with pytest.raises(ajs.SpecError, match="needs tls"):
        ajs.tool_task(tool="ranker.rank", idempotency="idempotent", assertion=assertion())


def _declare(path: str, config: dict[str, Any]) -> None:
    """Declares a tool task with raw config, through tool_task or task."""
    if path == "tool_task":
        ajs.tool_task(tool="ranker.rank", idempotency="idempotent", config=config)
    else:
        ajs.task(kind="tool", idempotency="idempotent", config={"tool": "ranker.rank", **config})


RAW_OK = {"tls": TLS.to_config(), "assertion": assertion().to_config()}


@pytest.mark.parametrize("path", ["tool_task", "task"])
@pytest.mark.parametrize(
    ("config", "match"),
    [
        ({"tls": {"anything": "goes"}}, "tls must set"),
        ({"tls": {**TLS.to_config(), "cert": "../escape.crt"}}, "tls cert"),
        ({"assertion": assertion().to_config()}, "needs tls"),
        ({**RAW_OK, "assertion": {**assertion().to_config(), "lifetime": 3600}}, "lifetime"),
        ({**RAW_OK, "assertion": {"iss": "i"}}, "assertion must set"),
    ],
)
def test_raw_tls_and_assertion_config_is_checked_when_defined(
    path: str, config: dict[str, Any], match: str
) -> None:
    # However a tool task gets its tls and assertion settings, the
    # definition-time checks apply.
    with pytest.raises(ajs.SpecError, match=match):
        _declare(path, config)


@pytest.mark.parametrize("path", ["tool_task", "task"])
def test_raw_assertion_config_without_the_extra_fails_when_defined(
    path: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    _declare(path, RAW_OK)  # fine with the extra
    monkeypatch.setattr(serviceauth, "crypto_available", lambda: False)
    with pytest.raises(ajs.SpecError, match=r"ajs\[serviceauth\]"):
        _declare(path, RAW_OK)


def test_without_the_extra_a_definition_fails(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(serviceauth, "crypto_available", lambda: False)
    with pytest.raises(ajs.SpecError, match=r"ajs\[serviceauth\]"):
        assertion()
    with pytest.raises(AgentConfigError, match=r"ajs\[serviceauth\]"):
        serviceauth.from_config({"assertion": rank.config["assertion"]}, "t")


def test_the_base_sdk_imports_without_cryptography() -> None:
    # A fresh interpreter in which cryptography cannot be imported.
    code = (
        "import sys\n"
        "sys.modules['cryptography'] = None\n"
        "import ajs\n"
        "from ajs import serviceauth\n"
        "assert not serviceauth.crypto_available()\n"
        "ajs.ClientTLS(cert='c', key='k', ca='a')\n"
        "try:\n"
        "    ajs.CallerAssertion(issuer='i', audience='a', tenant='t', principal='p',\n"
        "                        purpose='u', key_id='k', signing_key='s')\n"
        "except ajs.SpecError as e:\n"
        "    print(e)\n"
    )
    out = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, timeout=60)
    assert out.returncode == 0, out.stderr
    assert "ajs[serviceauth]" in out.stdout


@pytest.mark.parametrize(
    "setting",
    [
        "not a mapping",
        {"iss": "i"},
        {**assertion().to_config(), "sub": "spiffe://example.test/forged"},
        {**assertion().to_config(), "lifetime": 3600},
    ],
)
def test_malformed_assertion_settings_are_config_errors(setting: Any) -> None:
    with pytest.raises(AgentConfigError, match="assertion"):
        serviceauth.from_config({"assertion": setting}, "t")


# ---- signing ----------------------------------------------------------------


def test_signer_with_a_fixed_clock_and_jti_is_deterministic() -> None:
    key = ed25519.Ed25519PrivateKey.generate()
    claims = {
        "iss": "i",
        "aud": "a",
        "sub": SPIFFE_ID,
        "tenant": "t",
        "principal": "p",
        "purpose": "u",
    }
    s = serviceauth.Signer(
        key=key,
        kid="k1",
        claims=claims,
        lifetime=45,
        clock=lambda: 1_800_000_000.9,
        new_jti=lambda: "jti-synthetic",
    )
    token = s.token()
    assert token == s.token()  # Ed25519 signatures are deterministic
    header, body = verify(token, key.public_key())
    assert header == {"alg": "EdDSA", "typ": "JWT", "kid": "k1"}
    assert body == {**claims, "jti": "jti-synthetic", "iat": 1_800_000_000, "exp": 1_800_000_045}
    assert repr(s) == "Signer(lifetime=45)"  # no key or claims


# ---- calls ------------------------------------------------------------------


def test_every_http_call_carries_a_fresh_verified_assertion(env: Env) -> None:
    with env.server() as srv:
        tools.configure(http_tool(srv.url + "/ranker.v1.RankService/Rank"))
        before = int(time.time())
        call(signed_task())
        call(signed_task())  # a second attempt
        after = int(time.time())
    tokens = [bearer(s) for s in srv.seen]
    assert len(tokens) == 2 and tokens[0] != tokens[1]
    jtis = set()
    for token in tokens:
        header, claims = verify(token, env.public_key)
        assert header == {"alg": "EdDSA", "typ": "JWT", "kid": "kid-synthetic-1"}
        assert claims["sub"] == SPIFFE_ID
        assert claims["iss"] == "issuer-synthetic" and claims["aud"] == "audience-synthetic"
        assert claims["tenant"] == "tenant-synthetic-7"
        assert claims["principal"] == "principal-synthetic-3"
        assert claims["purpose"] == "purpose-synthetic-nightly"
        # Exactly the contract's claims; the key id is in the header only.
        assert set(claims) == {
            "iss",
            "aud",
            "sub",
            "tenant",
            "principal",
            "purpose",
            "jti",
            "iat",
            "exp",
        }
        assert before <= claims["iat"] <= after
        assert 0 < claims["exp"] - claims["iat"] <= 60
        jtis.add(claims["jti"])
    assert len(jtis) == 2


def test_every_mcp_request_gets_its_own_assertion(env: Env) -> None:
    def handle(seen: Seen) -> Reply:
        msg = seen.body
        if msg["method"] == "notifications/initialized":
            return Reply(202, None)
        result: dict[str, Any] = {"protocolVersion": tools.MCP_PROTOCOL_VERSION}
        if msg["method"] == "tools/call":
            result = {"structuredContent": {"id": 7}}
        return Reply(body={"jsonrpc": "2.0", "id": msg["id"], "result": result})

    with env.server(handler=handle) as srv:
        mcp = {"url": srv.url + "/mcp", "tool": "rank", "timeout": 5}
        tools.configure(tools.Tools.from_mapping({"ranker.rank": {"mcp": mcp}}))
        assert call(signed_task()) == {"id": 7}
    assert len(srv.seen) == 3
    claims = [verify(bearer(s), env.public_key)[1] for s in srv.seen]
    assert len({c["jti"] for c in claims}) == 3
    assert len({bearer(s) for s in srv.seen}) == 3
    assert all(c["sub"] == SPIFFE_ID for c in claims)


@pytest.mark.parametrize("status", [302, 307])
def test_a_redirect_never_carries_the_assertion_anywhere(env: Env, status: int) -> None:
    with (
        FakeServer(Reply(body={"ok": True})) as elsewhere,
        env.server(Reply(status, None, {"Location": elsewhere.url + "/collect"})) as srv,
    ):
        tools.configure(http_tool(srv.url + "/rank"))
        with pytest.raises(ToolError, match="redirect refused"):
            call(signed_task())
    assert elsewhere.seen == []
    assert len(srv.seen) == 1
    verify(bearer(srv.seen[0]), env.public_key)


def test_authorization_from_the_environment_and_an_assertion_conflict(
    env: Env, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("AJS_TEST_SYNTH_AUTH", "Bearer synthetic")
    with env.server() as srv:
        tools.configure(
            http_tool(srv.url, headers_from_env={"authorization": "AJS_TEST_SYNTH_AUTH"})
        )
        with pytest.raises(AgentConfigError, match="Authorization"):
            call(signed_task())
    assert srv.seen == []


def test_an_idempotency_header_named_authorization_conflicts(env: Env) -> None:
    with env.server() as srv:
        tools.configure(http_tool(srv.url, idempotency_header="Authorization"))
        with pytest.raises(AgentConfigError, match="idempotency header"):
            call(signed_task())
    assert srv.seen == []


def test_an_assertion_without_tls_at_run_time_is_refused(env: Env) -> None:
    tools.configure(http_tool("https://127.0.0.1:9/rank"))
    task = task_input("tool", config={"tool": "ranker.rank", "assertion": assertion().to_config()})
    with pytest.raises(AgentConfigError, match="needs tls"):
        call(task)


def _bad_key(env: Env, case: str) -> None:
    if case == "missing":
        (env.root / SIGNER_NAME).unlink()
    elif case == "not Ed25519":
        env.write_signing_key(ec.generate_private_key(ec.SECP256R1()))
    elif case == "encrypted":
        env.write_signing_key(ed25519.Ed25519PrivateKey.generate(), password=b"synthetic-pass")
    elif case == "not a key":
        (env.root / SIGNER_NAME).write_text("not a key")
    elif case == "raw key with another public half":
        seed, other = (_raw(ed25519.Ed25519PrivateKey.generate()) for _ in range(2))
        (env.root / SIGNER_NAME).write_bytes(base64.b64encode(seed[:32] + other[32:]))
    elif case == "raw key of the wrong length":
        (env.root / SIGNER_NAME).write_bytes(base64.b64encode(b"\x01" * 48))


def _raw(key: ed25519.Ed25519PrivateKey) -> bytes:
    """Seed followed by public key: Go's ed25519.PrivateKey form."""
    seed = key.private_bytes(
        serialization.Encoding.Raw, serialization.PrivateFormat.Raw, serialization.NoEncryption()
    )
    public = key.public_key().public_bytes(
        serialization.Encoding.Raw, serialization.PublicFormat.Raw
    )
    return seed + public


@pytest.mark.parametrize("raw_len", [32, 64])
def test_a_raw_base64_signing_key_works(env: Env, raw_len: int) -> None:
    key = ed25519.Ed25519PrivateKey.generate()
    (env.root / SIGNER_NAME).write_bytes(base64.b64encode(_raw(key)[:raw_len]) + b"\n")
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        call(signed_task())
    verify(bearer(srv.seen[0]), key.public_key())


@pytest.mark.parametrize(
    "case",
    [
        "missing",
        "not Ed25519",
        "encrypted",
        "not a key",
        "raw key with another public half",
        "raw key of the wrong length",
    ],
)
def test_unusable_signing_keys_are_config_errors(env: Env, case: str) -> None:
    _bad_key(env, case)
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        with captured_logs() as logs, pytest.raises(AgentConfigError) as e:
            call(signed_task())
    assert srv.seen == []
    assert str(env.root) not in str(e.value) and str(env.root) not in logs.getvalue()
    assert_safe_exception(e.value)


@pytest.mark.parametrize(
    "uris",
    [["https://example.test/not-spiffe"], [SPIFFE_ID, "spiffe://example.test/ns/ajs/sa/other"]],
)
def test_the_client_certificate_needs_exactly_one_spiffe_id(env: Env, uris: list[str]) -> None:
    sans: list[x509.GeneralName] = [x509.UniformResourceIdentifier(u) for u in uris]
    issued = env.ca._issue("workload", sans, ExtendedKeyUsageOID.CLIENT_AUTH, None)
    issued.write(env.root / "tool-client" / "tls.crt", env.root / "tool-client" / "tls.key")
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        with pytest.raises(AgentConfigError, match="exactly one SPIFFE ID"):
            call(signed_task())
    assert srv.seen == []


UNREADABLE = [
    ("signing key", PermissionError),
    ("signing key", FileNotFoundError),
    ("client certificate", PermissionError),
    ("client certificate", FileNotFoundError),
]

# The message names the credential that failed and the setting naming it.
UNREADABLE_MESSAGE = {
    "signing key": "the signing key named in assertion cannot be read",
    "client certificate": "the client certificate named in tls cannot be read",
}


def _fail_reading(
    env: Env, which: str, error: type[OSError], monkeypatch: pytest.MonkeyPatch
) -> None:
    """Make reading one secret file fail as the OS would, with the file's
    path in the error: not readable, or removed after it was resolved."""
    target = (env.root / (SIGNER_NAME if which == "signing key" else TLS.cert)).resolve()
    real = Path.read_bytes

    def read_bytes(self: Path) -> bytes:
        if self.resolve() == target:
            raise error(13 if error is PermissionError else 2, "synthetic read failure", str(self))
        return real(self)

    monkeypatch.setattr(Path, "read_bytes", read_bytes)


def _fail_checking(env: Env, which: str, monkeypatch: pytest.MonkeyPatch) -> None:
    """Make checking one secret file fail as the OS would when a directory
    on its path stops being searchable: is_file's stat raises
    PermissionError, with the path, instead of returning False."""
    target = (env.root / (SIGNER_NAME if which == "signing key" else TLS.cert)).resolve()
    real = Path.is_file

    def is_file(self: Path) -> bool:
        if self == target:
            raise PermissionError(13, "synthetic stat failure", str(self))
        return real(self)

    monkeypatch.setattr(Path, "is_file", is_file)


def _texts(exc: BaseException | None) -> list[str]:
    """Every text of an exception and of its whole cause/context chain."""
    out: list[str] = []
    while exc is not None:
        out += [str(exc), repr(exc), repr(exc.args)]
        exc = exc.__cause__ or exc.__context__
    return out


@pytest.mark.parametrize(
    ("name", "message"),
    [
        (SIGNER_NAME, "the signing key named in assertion is missing from AJS_SECRETS_DIR"),
        (TLS.cert, "the client certificate named in tls is missing from AJS_SECRETS_DIR"),
    ],
)
def test_a_secret_file_removed_before_the_call_names_its_credential(
    env: Env, name: str, message: str
) -> None:
    (env.root / name).unlink()
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        with pytest.raises(AgentConfigError, match=message) as e:
            call(signed_task())
    assert srv.seen == []
    assert str(env.root) not in str(e.value) and str(env.root.resolve()) not in str(e.value)


@pytest.mark.parametrize(("which", "error"), UNREADABLE)
def test_secret_files_that_cannot_be_read_are_config_errors_without_paths(
    env: Env, monkeypatch: pytest.MonkeyPatch, which: str, error: type[OSError]
) -> None:
    _fail_reading(env, which, error, monkeypatch)
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        task = signed_task()
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(AgentConfigError, match=UNREADABLE_MESSAGE[which]) as e:
                agent.finish({"items": ["a"]}, task, ctx)
            f = agent.failure(e.value, ctx)
    assert srv.seen == []
    assert f.safe and f.non_retryable and UNREADABLE_MESSAGE[which] in f.message
    assert e.value.__cause__ is None and e.value.__context__ is None
    for text in (*_texts(e.value), f.message, json.dumps(f.details), logs.getvalue()):
        assert str(env.root) not in text and str(env.root.resolve()) not in text
    assert_safe_exception(e.value)


@pytest.mark.parametrize("which", ["signing key", "client certificate"])
def test_secret_files_that_cannot_be_checked_are_config_errors_without_paths(
    env: Env, monkeypatch: pytest.MonkeyPatch, which: str
) -> None:
    _fail_checking(env, which, monkeypatch)
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        task = signed_task()
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(AgentConfigError, match=UNREADABLE_MESSAGE[which]) as e:
                agent.finish({"items": ["a"]}, task, ctx)
            f = agent.failure(e.value, ctx)
    assert srv.seen == []
    assert f.safe and f.non_retryable
    assert e.value.__cause__ is None and e.value.__context__ is None
    for text in (*_texts(e.value), f.message, json.dumps(f.details), logs.getvalue()):
        assert str(env.root) not in text and str(env.root.resolve()) not in text
    assert_safe_exception(e.value)


@pytest.mark.parametrize(("which", "error"), UNREADABLE)
def test_the_worker_logs_unreadable_secrets_without_paths_or_tracebacks(
    env: Env, monkeypatch: pytest.MonkeyPatch, which: str, error: type[OSError]
) -> None:
    _fail_reading(env, which, error, monkeypatch)
    payload = {
        "namespace_id": "ns-1",
        "run_id": "run-1",
        "job_version_id": "v-1",
        "task_id": "rank",
        "item_index": None,
        "attempt": 1,
        "kind": "tool",
        "function": "tests:rank",
        "args": {},
        "config": signed_task().config,
        "idempotency_mode": "idempotent",
        "output_schema": None,
    }
    buf = io.StringIO()
    handler = logging.StreamHandler(buf)
    root = logging.getLogger()
    old = root.level
    root.addHandler(handler)
    root.setLevel(logging.DEBUG)
    try:
        with env.server() as srv:
            tools.configure(http_tool(srv.url))
            act = worker.make_activity(
                "tests:rank",
                lambda: {"items": ["a"]},
                worker.Config(module="tests", task_queue="q"),
                None,
            )
            with pytest.raises(ApplicationError) as info:
                asyncio.run(ActivityEnvironment().run(act, payload))
    finally:
        root.removeHandler(handler)
        root.setLevel(old)
    err = info.value
    assert srv.seen == []
    assert err.type == "AgentConfigError" and err.non_retryable and err.__cause__ is None
    assert UNREADABLE_MESSAGE[which] in err.message
    logged = buf.getvalue()
    assert "Traceback" not in logged and UNREADABLE_MESSAGE[which] in logged
    for text in (err.message, repr(err.details), logged):
        assert str(env.root) not in text and str(env.root.resolve()) not in text


def test_tokens_and_claims_stay_out_of_errors_and_logs(env: Env) -> None:
    with env.server(Reply(500, {"error": "synthetic"})) as srv:
        tools.configure(http_tool(srv.url))
        task = signed_task()
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(ToolError) as e:
                agent.finish({"items": ["a"]}, task, ctx)
            f = agent.failure(e.value, ctx)
    token = bearer(srv.seen[0])
    texts = (str(e.value), repr(e.value), f.message, json.dumps(f.details), logs.getvalue())
    for text in texts:
        assert token not in text and token.split(".")[2] not in text
        for value in ("tenant-synthetic-7", "principal-synthetic-3", "purpose-synthetic-nightly"):
            assert value not in text


def test_a_rotated_signing_key_is_read_again(env: Env) -> None:
    with env.server() as srv:
        tools.configure(http_tool(srv.url))
        call(signed_task())
        new = ed25519.Ed25519PrivateKey.generate()
        env.write_signing_key(new)
        call(signed_task())
    verify(bearer(srv.seen[0]), env.public_key)
    verify(bearer(srv.seen[1]), new.public_key())
