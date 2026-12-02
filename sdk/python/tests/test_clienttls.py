"""Mutual TLS for tool tasks: client certificates named under
AJS_SECRETS_DIR, against a local fake https server that requires one.

Every certificate is a throwaway made by tests/pki.py for this run.
"""

from __future__ import annotations

import ssl
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import pytest
from agentkit import assert_safe_exception, captured_logs, running, task_input
from fakehttp import FakeServer, Reply, Seen
from pki import CA, Issued, server_context

import ajs
from ajs import agent, clienttls, runtime, tools
from ajs.errors import AgentConfigError, ToolError

SPIFFE_ID = "spiffe://example.test/ns/ajs/sa/worker"
TLS = ajs.ClientTLS(cert="tool-client/tls.crt", key="tool-client/tls.key", ca="tool-ca/ca.crt")


@dataclass
class Pki:
    ca: CA
    client: Issued
    root: Path
    server_dir: Path

    def server(self, ca: CA | None = None) -> FakeServer:
        """An https server whose certificate is signed by ``ca`` (default:
        the trusted CA) and that requires a client certificate."""
        issuer = ca or self.ca
        # Client certificates must always come from the trusted CA.
        ctx = server_context(self.ca, issuer.server(), self.server_dir)
        return FakeServer(handler=_reply, ssl_context=ctx)


def _reply(seen: Seen) -> Reply:
    return Reply(body={"ok": True, "path": seen.path})


@pytest.fixture
def pki(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Pki]:
    ca = CA()
    client = ca.client(SPIFFE_ID)
    root = tmp_path / "secrets"
    client.write(root / "tool-client" / "tls.crt", root / "tool-client" / "tls.key")
    (root / "tool-ca").mkdir(parents=True)
    (root / "tool-ca" / "ca.crt").write_bytes(ca.pem)
    server_dir = tmp_path / "server"
    server_dir.mkdir()
    monkeypatch.setenv(clienttls.SECRETS_DIR_ENV, str(root))
    yield Pki(ca, client, root, server_dir)
    tools.configure(None)


def tool_at(url: str) -> tools.Tools:
    entry = {"http": {"url": url, "timeout": 5}, "input_schema": {"type": "object"}}
    return tools.Tools.from_mapping({"blog.publish": entry})


def tls_task(tls: dict[str, Any] | None = None, **kw: Any) -> runtime.TaskInput:
    config = {"tool": "blog.publish", "tls": tls if tls is not None else TLS.to_config()}
    return task_input("tool", config=config, **kw)


def uri_sans(peer_cert: Any) -> list[str]:
    return [v for k, v in (peer_cert or {}).get("subjectAltName", ()) if k == "URI"]


def call(task: runtime.TaskInput, args: dict[str, Any] | None = None) -> Any:
    with running(task) as ctx:
        return agent.finish(args or {"draft": "x"}, task, ctx)


def test_http_tool_presents_the_client_certificate(pki: Pki) -> None:
    with pki.server() as srv:
        tools.configure(tool_at(srv.url + "/rank"))
        out = call(tls_task())
    assert out == {"ok": True, "path": "/rank"}
    assert len(srv.seen) == 1 and uri_sans(srv.seen[0].peer_cert) == [SPIFFE_ID]


def test_mcp_tool_presents_the_client_certificate_on_every_request(pki: Pki) -> None:
    def handle(seen: Seen) -> Reply:
        msg = seen.body
        if msg["method"] == "notifications/initialized":
            return Reply(202, None)
        result: dict[str, Any] = {"protocolVersion": tools.MCP_PROTOCOL_VERSION}
        if msg["method"] == "tools/call":
            result = {"structuredContent": {"id": 7}}
        return Reply(body={"jsonrpc": "2.0", "id": msg["id"], "result": result})

    ctx = server_context(pki.ca, pki.ca.server(), pki.server_dir)
    with FakeServer(handler=handle, ssl_context=ctx) as srv:
        mcp = {"url": srv.url + "/mcp", "tool": "publish", "timeout": 5}
        tools.configure(tools.Tools.from_mapping({"blog.publish": {"mcp": mcp}}))
        out = call(tls_task())
    assert out == {"id": 7}
    assert [s.body["method"] for s in srv.seen] == [
        "initialize",
        "notifications/initialized",
        "tools/call",
    ]
    assert all(uri_sans(s.peer_cert) == [SPIFFE_ID] for s in srv.seen)


def test_tls_needs_an_https_url(pki: Pki) -> None:
    with FakeServer(Reply(body={})) as srv:
        tools.configure(tool_at(srv.url))
        with pytest.raises(AgentConfigError, match="https"):
            call(tls_task())
    assert srv.seen == []


def test_tls_needs_the_secrets_dir(pki: Pki, monkeypatch: pytest.MonkeyPatch) -> None:
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    monkeypatch.delenv(clienttls.SECRETS_DIR_ENV)
    with pytest.raises(AgentConfigError, match="AJS_SECRETS_DIR"):
        call(tls_task())
    monkeypatch.setenv(clienttls.SECRETS_DIR_ENV, str(pki.root / "nope"))
    with pytest.raises(AgentConfigError, match="AJS_SECRETS_DIR"):
        call(tls_task())


def test_a_secrets_dir_that_cannot_be_checked_is_a_config_error(
    pki: Pki, monkeypatch: pytest.MonkeyPatch
) -> None:
    # The stat behind is_dir raises PermissionError, with the path, when a
    # parent directory is not searchable; it must not escape.
    target = pki.root.resolve()
    real = Path.is_dir

    def is_dir(self: Path) -> bool:
        if self == target:
            raise PermissionError(13, "synthetic stat failure", str(self))
        return real(self)

    monkeypatch.setattr(Path, "is_dir", is_dir)
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    with pytest.raises(AgentConfigError, match="AJS_SECRETS_DIR") as e:
        call(tls_task())
    assert e.value.__cause__ is None and e.value.__context__ is None
    assert str(pki.root) not in str(e.value) and str(target) not in str(e.value)


def _broken(pki: Pki, case: str) -> dict[str, str]:
    """A tls setting naming files that cannot be used."""
    names = TLS.to_config()
    other = CA().client(SPIFFE_ID)
    if case == "missing file":
        names["cert"] = "tool-client/missing.crt"
    elif case == "key of another certificate":
        (pki.root / "other.key").write_bytes(other.key_pem)
        names["key"] = "other.key"
    elif case == "not a CA bundle":
        (pki.root / "junk.crt").write_text("not a certificate")
        names["ca"] = "junk.crt"
    elif case == "encrypted key":
        locked = pki.ca.client(SPIFFE_ID, password=b"synthetic-passphrase")
        locked.write(pki.root / "locked.crt", pki.root / "locked.key")
        names["cert"], names["key"] = "locked.crt", "locked.key"
    elif case == "a directory":
        names["cert"] = "tool-client"
    return names


UNUSABLE = [
    "missing file",
    "key of another certificate",
    "not a CA bundle",
    "encrypted key",
    "a directory",
]


@pytest.mark.parametrize("case", UNUSABLE)
def test_unusable_files_are_config_errors(pki: Pki, case: str) -> None:
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    task = tls_task(_broken(pki, case))
    with captured_logs() as logs, running(task) as ctx:
        with pytest.raises(AgentConfigError) as e:
            agent.finish({"draft": "x"}, task, ctx)
        f = agent.failure(e.value, ctx)
    assert f.non_retryable
    for text in (str(e.value), f.message, logs.getvalue()):
        assert str(pki.root) not in text and "PRIVATE KEY" not in text
    assert_safe_exception(e.value)


BAD_NAMES = [
    "",
    "../outside.crt",
    "/etc/ssl/cert.pem",
    "a//b",
    "./a",
    "a/../b",
    "a\\b",
    "a b",
    "x" * 256,
]


@pytest.mark.parametrize("name", BAD_NAMES)
def test_bad_names_are_refused_when_defined_and_when_run(pki: Pki, name: str) -> None:
    with pytest.raises(ajs.SpecError, match="tls cert"):
        ajs.ClientTLS(cert=name, key="k", ca="c")
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    with pytest.raises(AgentConfigError, match="relative secret names"):
        call(tls_task({**TLS.to_config(), "cert": name}))


@pytest.mark.parametrize(
    "setting", ["tool-client/tls.crt", {"cert": "a", "key": "b"}, {**TLS.to_config(), "extra": "x"}]
)
def test_malformed_tls_settings_are_config_errors(pki: Pki, setting: Any) -> None:
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    task = task_input("tool", config={"tool": "blog.publish", "tls": setting})
    with pytest.raises(AgentConfigError):
        call(task)


def test_a_link_out_of_the_secrets_dir_is_refused(pki: Pki, tmp_path: Path) -> None:
    outside = tmp_path / "elsewhere"
    pki.client.write(outside / "tls.crt", outside / "tls.key")
    (pki.root / "tool-client" / "escape.crt").symlink_to(outside / "tls.crt")
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    with pytest.raises(
        AgentConfigError, match="the client certificate named in tls lies outside AJS_SECRETS_DIR"
    ) as e:
        call(tls_task({**TLS.to_config(), "cert": "tool-client/escape.crt"}))
    assert str(tmp_path) not in str(e.value)


@pytest.mark.parametrize(
    ("setting", "credential"),
    [("cert", "client certificate"), ("key", "client key"), ("ca", "CA bundle")],
)
def test_a_missing_file_names_its_credential(pki: Pki, setting: str, credential: str) -> None:
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    with pytest.raises(
        AgentConfigError, match=f"the {credential} named in tls is missing from AJS_SECRETS_DIR"
    ) as e:
        call(tls_task({**TLS.to_config(), setting: "tool-client/missing.pem"}))
    assert str(pki.root) not in str(e.value) and str(pki.root.resolve()) not in str(e.value)


def test_a_kubernetes_secret_mount_layout_works(pki: Pki) -> None:
    # Kubernetes mounts a secret as <dir>/..data -> ..<timestamp>/ and
    # <dir>/<key> -> ..data/<key>: links that stay inside the directory.
    mount = pki.root / "tool-mount"
    stamp = mount / "..2026_11_30_00_00_00.000000001"
    pki.client.write(stamp / "tls.crt", stamp / "tls.key")
    (mount / "..data").symlink_to(stamp.name)
    for key in ("tls.crt", "tls.key"):
        (mount / key).symlink_to(Path("..data") / key)
    mounted = {**TLS.to_config(), "cert": "tool-mount/tls.crt", "key": "tool-mount/tls.key"}
    with pki.server() as srv:
        tools.configure(tool_at(srv.url))
        call(tls_task(mounted))
    assert uri_sans(srv.seen[0].peer_cert) == [SPIFFE_ID]


def test_a_server_the_ca_bundle_does_not_trust_is_refused(pki: Pki) -> None:
    with pki.server(ca=CA("another synthetic CA")) as srv:
        tools.configure(tool_at(srv.url))
        with pytest.raises(ToolError, match="TLS handshake failed") as e:
            call(tls_task())
    assert srv.seen == []
    assert_safe_exception(e.value)


def test_https_to_http_redirect_is_refused(pki: Pki) -> None:
    with FakeServer(Reply(body={"ok": True})) as plain:
        moved = Reply(302, None, {"Location": plain.url + "/rank"})
        ctx = server_context(pki.ca, pki.ca.server(), pki.server_dir)
        with FakeServer(moved, ssl_context=ctx) as srv:
            tools.configure(tool_at(srv.url + "/rank"))
            with pytest.raises(ToolError, match="redirect refused") as e:
                call(tls_task())
    assert plain.seen == [] and len(srv.seen) == 1
    assert not e.value.retryable


def test_rotated_certificates_are_read_again(pki: Pki) -> None:
    with pki.server() as srv:
        tools.configure(tool_at(srv.url))
        call(tls_task())
        rotated = pki.ca.client(SPIFFE_ID + "-2")
        rotated.write(pki.root / "tool-client" / "tls.crt", pki.root / "tool-client" / "tls.key")
        call(tls_task())
    assert [uri_sans(s.peer_cert) for s in srv.seen] == [[SPIFFE_ID], [SPIFFE_ID + "-2"]]


SERVER_NAME = "ranker-server.example.test"


def named_server(pki: Pki, ca: CA | None = None) -> FakeServer:
    """An https server on 127.0.0.1 whose certificate names only
    SERVER_NAME (no IP), so the URL's host is not on it."""
    issued = (ca or pki.ca).server(dns_names=(SERVER_NAME,), ip=False)
    ctx = server_context(pki.ca, issued, pki.server_dir)
    return FakeServer(Reply(body={"ok": True}), ssl_context=ctx)


def test_the_expected_server_name_replaces_the_urls_host(pki: Pki) -> None:
    named = {**TLS.to_config(), "server_name": SERVER_NAME}
    with named_server(pki) as srv:
        tools.configure(tool_at(srv.url + "/rank"))
        # The URL's host, 127.0.0.1, is not on the certificate.
        with pytest.raises(ToolError, match="TLS handshake failed"):
            call(tls_task())
        assert call(tls_task(named)) == {"ok": True}
    assert len(srv.seen) == 1 and uri_sans(srv.seen[0].peer_cert) == [SPIFFE_ID]


def test_the_server_certificate_is_still_verified_with_a_server_name(pki: Pki) -> None:
    # A name the certificate does not carry, and the right name on a
    # certificate from a CA the bundle does not trust, both fail.
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    for server, name in (
        (named_server(pki), "other-server.example.test"),
        (named_server(pki, CA("another synthetic CA")), SERVER_NAME),
    ):
        with server as srv:
            tools.configure(tool_at(srv.url))
            with pytest.raises(ToolError, match="TLS handshake failed"):
                call(tls_task({**TLS.to_config(), "server_name": name}))
        assert srv.seen == []


def test_verification_is_never_turned_off(pki: Pki) -> None:
    default_flags = ssl.create_default_context().verify_flags
    for tls in (TLS, ajs.ClientTLS(TLS.cert, TLS.key, TLS.ca, server_name=SERVER_NAME)):
        ctx = clienttls.ssl_context(tls, "t")
        assert ctx.verify_mode == ssl.CERT_REQUIRED and ctx.check_hostname
        # At least as strict as this Python's default client context.
        assert ctx.verify_flags & default_flags == default_flags


@pytest.mark.parametrize(
    "name", ["", "has space.example", "-lead.example", "a" * 64 + ".example", "x/y", "1.2.3.4/8"]
)
def test_bad_server_names_are_refused_when_defined_and_when_run(pki: Pki, name: str) -> None:
    with pytest.raises(ajs.SpecError, match="server_name"):
        ajs.ClientTLS(cert="c", key="k", ca="a", server_name=name)
    tools.configure(tool_at("https://127.0.0.1:9/rank"))
    with pytest.raises(AgentConfigError, match="server_name"):
        call(tls_task({**TLS.to_config(), "server_name": name}))


@ajs.tool_task(tool="blog.publish", idempotency="idempotent", tls=TLS)
def publish(draft: str) -> dict[str, str]:
    return {"draft": draft}


def test_the_definition_holds_only_the_names() -> None:
    assert publish.config == {"tool": "blog.publish", "tls": TLS.to_config()}
    assert clienttls.from_config({"tls": TLS.to_config()}, "t") == TLS
    assert clienttls.from_config({}, "t") is None
    named = ajs.ClientTLS(TLS.cert, TLS.key, TLS.ca, server_name=SERVER_NAME)
    assert named.to_config() == {**TLS.to_config(), "server_name": SERVER_NAME}
    assert clienttls.from_config({"tls": named.to_config()}, "t") == named
