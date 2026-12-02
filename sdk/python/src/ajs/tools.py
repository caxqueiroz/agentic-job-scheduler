"""Declared tools for ``tool`` tasks: HTTP endpoints and MCP tools.

A deployment declares its tools in a JSON file named by ``AJS_TOOLS_FILE``::

    {
      "blog.publish": {
        "http": {"url": "https://blog.internal/publish", "method": "POST",
                 "headers_from_env": {"Authorization": "BLOG_AUTH"},
                 "timeout": 30, "idempotency_header": "Idempotency-Key"},
        "input_schema": {"type": "object", "required": ["draft"]}
      },
      "search": {
        "mcp": {"url": "https://mcp.internal/mcp", "tool": "search", "timeout": 30,
                "idempotency_argument": "request_key"},
        "input_schema": {"type": "object"}
      }
    }

A tool task's function returns the tool's arguments. The worker validates them
against ``input_schema``, calls the tool and returns the tool's result as the
task's outputs.

Every call carries the task's idempotency key, the same on every attempt and
different for each fan-out item: in the ``Idempotency-Key`` header (or
``idempotency_header``) for HTTP, and in ``params._meta.idempotency_key`` of
``tools/call`` for MCP. With ``idempotency_argument`` an MCP tool also gets
the key as that argument; the schema must then allow it. Header values from
``headers_from_env`` and the key are never logged.

A tool task's ``tls`` setting (:class:`~ajs.clienttls.ClientTLS`) makes every
request of the call present a client certificate over https; see
:mod:`ajs.clienttls`. Its ``assertion`` setting
(:class:`~ajs.serviceauth.CallerAssertion`) adds a fresh signed caller
assertion to every request; see :mod:`ajs.serviceauth`. Redirects are never
followed.

Errors are classified: :class:`~ajs.errors.ToolError`,
:class:`~ajs.errors.ToolTimeout`, :class:`~ajs.errors.RateLimited`,
:class:`~ajs.errors.InvalidToolArguments` and :class:`~ajs.errors.UnknownTool`.
"""

from __future__ import annotations

import itertools
import json
import os
import ssl
import threading
from collections.abc import Mapping
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Final

from . import _http, clienttls, serviceauth
from .clienttls import ClientTLS
from .errors import (
    AgentConfigError,
    InvalidToolArguments,
    RateLimited,
    SafeError,
    ToolError,
    ToolTimeout,
    UnknownTool,
)
from .schema import check_supported, validate
from .serviceauth import CallerAssertion

DEFAULT_TIMEOUT: Final = 30.0
#: Methods an http tool may use. Arguments are always sent as a JSON body,
#: so methods without a body (GET, DELETE) are refused when tools load.
HTTP_METHODS: Final = ("POST", "PUT", "PATCH")
DEFAULT_IDEMPOTENCY_HEADER: Final = "Idempotency-Key"
MCP_PROTOCOL_VERSION: Final = "2025-06-18"
#: JSON-RPC error codes treated as rate limits.
_RATE_LIMIT_CODES: Final = (429, -32029)


@dataclass(frozen=True)
class Tool:
    name: str
    kind: str  # "http" or "mcp"
    url: str
    input_schema: Mapping[str, Any] = field(default_factory=dict)
    method: str = "POST"
    headers_from_env: Mapping[str, str] = field(default_factory=dict)
    timeout: float = DEFAULT_TIMEOUT
    idempotency_header: str = DEFAULT_IDEMPOTENCY_HEADER
    #: MCP only: the remote tool's name.
    tool: str = ""
    #: MCP only: also pass the idempotency key as this argument.
    idempotency_argument: str | None = None

    def __repr__(self) -> str:  # header values are secrets: never print them
        return f"Tool({self.name!r}, kind={self.kind!r})"


def _tool_from(name: str, entry: object) -> Tool:
    if not isinstance(entry, Mapping):
        raise AgentConfigError("tools", "each tool must be a JSON object")
    kinds = [k for k in ("http", "mcp") if k in entry]
    if len(kinds) != 1 or not isinstance(entry[kinds[0]], Mapping):
        raise AgentConfigError("tools", "each tool needs exactly one of http or mcp")
    kind = kinds[0]
    c: Mapping[str, Any] = entry[kind]
    url = c.get("url")
    if not isinstance(url, str) or not url.startswith(("http://", "https://")):
        raise AgentConfigError("tools", "a tool url must be an http(s) URL")
    schema = entry.get("input_schema", {})
    headers = c.get("headers_from_env", {})
    if not isinstance(schema, Mapping) or not isinstance(headers, Mapping):
        raise AgentConfigError("tools", "input_schema and headers_from_env must be JSON objects")
    check_supported(schema, f"tool {name} input_schema")
    method = str(c.get("method", "POST")).upper()
    if kind == "mcp":
        method = "POST"  # the MCP transport always posts
    elif method not in HTTP_METHODS:
        raise AgentConfigError("tools", "an http tool method must be POST, PUT or PATCH")
    timeout = c.get("timeout", DEFAULT_TIMEOUT)
    if isinstance(timeout, bool) or not isinstance(timeout, int | float) or timeout <= 0:
        raise AgentConfigError("tools", "a tool timeout must be a positive number of seconds")
    remote = c.get("tool", "")
    if kind == "mcp" and (not isinstance(remote, str) or not remote):
        raise AgentConfigError("tools", "an mcp tool needs the remote tool name")
    arg = c.get("idempotency_argument")
    return Tool(
        name=name,
        kind=kind,
        url=url,
        input_schema=dict(schema),
        method=method,
        headers_from_env={str(k): str(v) for k, v in headers.items()},
        timeout=float(timeout),
        idempotency_header=str(c.get("idempotency_header", DEFAULT_IDEMPOTENCY_HEADER)),
        tool=remote if isinstance(remote, str) else "",
        idempotency_argument=arg if isinstance(arg, str) and arg else None,
    )


@dataclass(frozen=True)
class Tools:
    """A deployment's declared tools."""

    tools: Mapping[str, Tool] = field(default_factory=dict)

    @classmethod
    def from_mapping(cls, data: object) -> Tools:
        if not isinstance(data, Mapping):
            raise AgentConfigError("tools", "the tools file must be a JSON object of tools")
        return cls({str(k): _tool_from(str(k), v) for k, v in data.items()})

    @classmethod
    def from_file(cls, path: str | Path) -> Tools:
        try:
            data = json.loads(Path(path).read_text(encoding="utf-8"))
        except (OSError, ValueError):
            raise AgentConfigError("tools", "the tools file cannot be read as JSON") from None
        return cls.from_mapping(data)

    @classmethod
    def from_env(cls, env: Mapping[str, str] | None = None) -> Tools:
        env = os.environ if env is None else env
        path = env.get("AJS_TOOLS_FILE")
        return cls.from_file(path) if path else cls()

    def get(self, name: str) -> Tool:
        t = self.tools.get(name)
        if t is None:
            raise UnknownTool(name, "this deployment does not declare the tool")
        return t


def _tool_errors(tool: str) -> tuple[_http.ErrorFactory, _http.ErrorFactory]:
    def error(description: str, status: int | None, retryable: bool) -> SafeError:
        return ToolError(tool, description, status=status, retryable=retryable)

    def timeout(description: str, status: int | None, retryable: bool) -> SafeError:
        return ToolTimeout(tool, description, status=status, retryable=retryable)

    return error, timeout


def _headers(tool: Tool, signer: serviceauth.Signer | None = None) -> dict[str, str]:
    """Headers for one request. With a signer, a fresh caller assertion:
    every request gets its own token."""
    out: dict[str, str] = {}
    for header, var in tool.headers_from_env.items():
        value = os.environ.get(var)
        if value is None:
            raise AgentConfigError(
                tool.name, "an environment variable named in headers_from_env is not set"
            )
        out[header] = value
    if signer is not None:
        out["Authorization"] = "Bearer " + signer.token()
    return out


def call(
    tool: Tool,
    arguments: Mapping[str, Any],
    idempotency_key: str,
    *,
    tls: ClientTLS | None = None,
    assertion: CallerAssertion | None = None,
) -> dict[str, Any]:
    """Validate ``arguments`` and call ``tool``. Returns the tool's result as
    a JSON object (a non-object result is returned as ``{"result": ...}``).

    With ``tls``, every request of the call presents that client certificate
    and trusts only that CA bundle; the tool's URL must then be https. With
    ``assertion`` (which needs ``tls``), every request also carries a fresh
    signed caller assertion as ``Authorization: Bearer``. The files are read
    for each call, so rotated secrets are picked up."""
    args = dict(arguments)
    if tool.kind == "mcp" and tool.idempotency_argument:
        args[tool.idempotency_argument] = idempotency_key
    problems = validate(args, tool.input_schema)
    if problems:
        raise InvalidToolArguments(
            tool.name, "arguments do not match the input schema: " + ", ".join(problems)
        )
    context = None
    signer = None
    if assertion is not None:
        if tls is None:
            raise AgentConfigError(tool.name, "a caller assertion needs tls")
        if any(h.lower() == "authorization" for h in tool.headers_from_env):
            raise AgentConfigError(
                tool.name,
                "a tool that sets Authorization from the environment cannot send an assertion",
            )
        if tool.kind == "http" and tool.idempotency_header.lower() == "authorization":
            raise AgentConfigError(
                tool.name,
                "a tool whose idempotency header is Authorization cannot send an assertion",
            )
    if tls is not None:
        if not tool.url.startswith("https://"):
            raise AgentConfigError(tool.name, "a tool task with tls needs an https tool url")
        context = clienttls.ssl_context(tls, tool.name)
        if assertion is not None:
            signer = serviceauth.signer(assertion, tls, tool.name)
    if tool.kind == "http":
        return _call_http(tool, args, idempotency_key, context, signer)
    return _MCPSession(tool, context, signer).call(args, idempotency_key)


def _as_object(value: Any) -> dict[str, Any]:
    return dict(value) if isinstance(value, Mapping) else {"result": value}


def _call_http(
    tool: Tool,
    args: Mapping[str, Any],
    key: str,
    context: ssl.SSLContext | None,
    signer: serviceauth.Signer | None = None,
) -> dict[str, Any]:
    error, timeout = _tool_errors(tool.name)
    headers = _headers(tool, signer)
    headers[tool.idempotency_header] = key
    resp = _http.post_json(
        tool.url,
        args,
        headers=headers,
        timeout=tool.timeout,
        source=tool.name,
        error=error,
        timeout_error=timeout,
        method=tool.method,
        ssl_context=context,
    )
    if not resp.body.strip():
        return {}
    try:
        data = resp.json()
    except (UnicodeDecodeError, ValueError):
        data = _INVALID
    if data is _INVALID:
        raise ToolError(tool.name, "response is not JSON", status=resp.status)
    return _as_object(data)


_INVALID: Final = object()
_ids = itertools.count(1)
_ids_lock = threading.Lock()


def _next_id() -> int:
    with _ids_lock:
        return next(_ids)


class _MCPSession:
    """A minimal MCP client over streamable HTTP: ``initialize``, then one
    ``tools/call``. Responses may be JSON or a server-sent event stream."""

    def __init__(
        self,
        tool: Tool,
        context: ssl.SSLContext | None = None,
        signer: serviceauth.Signer | None = None,
    ) -> None:
        self.tool = tool
        self.context = context
        self.signer = signer
        self.session: str | None = None
        self.error, self.timeout_error = _tool_errors(tool.name)

    def _rpc(self, method: str, params: Mapping[str, Any], *, notify: bool = False) -> Any:
        headers = _headers(self.tool, self.signer)
        headers["Accept"] = "application/json, text/event-stream"
        headers["MCP-Protocol-Version"] = MCP_PROTOCOL_VERSION
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        msg: dict[str, Any] = {"jsonrpc": "2.0", "method": method, "params": dict(params)}
        rid = None
        if not notify:
            rid = _next_id()
            msg["id"] = rid

        def is_reply(event: Any) -> bool:
            # Streams may carry server requests and notifications first.
            if not isinstance(event, Mapping):
                return False
            return bool(event.get("id") == rid and "method" not in event)

        resp = _http.post_json(
            self.tool.url,
            msg,
            headers=headers,
            timeout=self.tool.timeout,
            source=self.tool.name,
            error=self.error,
            timeout_error=self.timeout_error,
            accept_event=None if notify else is_reply,
            ssl_context=self.context,
        )
        sid = _http.request_id(resp.headers, "mcp-session-id")
        if sid:
            self.session = sid
        if notify:
            return None
        reply = self._reply(resp, rid)
        err = reply.get("error")
        if isinstance(err, Mapping):
            code = err.get("code")
            if code in _RATE_LIMIT_CODES:
                data = err.get("data")
                after = data.get("retry_after") if isinstance(data, Mapping) else None
                seconds = None
                if isinstance(after, int | float) and not isinstance(after, bool):
                    seconds = float(after)
                raise RateLimited(self.tool.name, "rate limited", retry_after=seconds)
            raise ToolError(self.tool.name, f"{method} returned a JSON-RPC error", retryable=False)
        return reply.get("result")

    def _reply(self, resp: _http.Response, rid: int | None) -> Mapping[str, Any]:
        # An event stream was already read up to the matching reply by
        # _http.post_json; an empty body means it ended without one.
        if not resp.body.strip():
            raise ToolError(self.tool.name, "no JSON-RPC reply", status=resp.status)
        try:
            msg = json.loads(resp.body.decode("utf-8"))
        except (UnicodeDecodeError, ValueError):
            msg = None
        if isinstance(msg, Mapping) and msg.get("id") != rid:
            msg = None
        if not isinstance(msg, Mapping):
            raise ToolError(
                self.tool.name, "response is not a JSON-RPC message", status=resp.status
            )
        return msg

    def call(self, args: Mapping[str, Any], key: str) -> dict[str, Any]:
        init = {
            "protocolVersion": MCP_PROTOCOL_VERSION,
            "capabilities": {},
            "clientInfo": {"name": "ajs-worker", "version": "1"},
        }
        self._rpc("initialize", init)
        self._rpc("notifications/initialized", {}, notify=True)
        call = {
            "name": self.tool.tool,
            "arguments": dict(args),
            "_meta": {"idempotency_key": key},
        }
        result = self._rpc("tools/call", call)
        if not isinstance(result, Mapping):
            raise ToolError(self.tool.name, "tools/call returned no result")
        if result.get("isError"):
            raise ToolError(self.tool.name, "the tool reported an error", retryable=False)
        structured = result.get("structuredContent")
        if isinstance(structured, Mapping):
            return dict(structured)
        return {"content": list(result.get("content") or [])}


_tools_lock = threading.Lock()
_tools: Tools | None = None


def configure(tools: Tools | None) -> None:
    """Set the declared tools (None: read ``AJS_TOOLS_FILE`` on next use)."""
    global _tools
    with _tools_lock:
        _tools = tools


def current_tools() -> Tools:
    global _tools
    with _tools_lock:
        current = _tools
        if current is None:
            current = Tools.from_env()
            _tools = current
        return current
