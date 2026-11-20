"""A minimal MCP client over streamable HTTP, for the end-to-end checks.

Standard library only. It sends ``initialize`` and
``notifications/initialized``, then ``tools/call``; it keeps the
``Mcp-Session-Id`` the server gives and accepts replies as JSON or as a
server-sent event stream.
"""

from __future__ import annotations

import itertools
import json
import urllib.error
import urllib.request
from collections.abc import Mapping
from typing import Any

from e2e_common import sse_messages

PROTOCOL_VERSION = "2025-06-18"


class MCPError(Exception):
    """A JSON-RPC error, or a tool result with isError set."""


def reply_for(body: str, content_type: str, request_id: int) -> dict[str, Any]:
    """Return the JSON-RPC response with ``request_id`` from a reply body."""
    if "text/event-stream" in content_type:
        messages = sse_messages(body)
    else:
        parsed = json.loads(body)
        messages = parsed if isinstance(parsed, list) else [parsed]
    for m in messages:
        if isinstance(m, dict) and m.get("id") == request_id:
            return m
    raise MCPError(f"no response to request {request_id}")


def tool_result(response: Mapping[str, Any]) -> dict[str, Any]:
    """Return a tool call's structured output; raise MCPError for an error."""
    if "error" in response:
        raise MCPError(f"JSON-RPC error: {response['error']}")
    result = response.get("result") or {}
    texts = [c.get("text", "") for c in result.get("content", []) if c.get("type") == "text"]
    if result.get("isError"):
        raise MCPError("tool error: " + " ".join(texts))
    structured = result.get("structuredContent")
    if isinstance(structured, dict):
        return structured
    if texts:
        out = json.loads(texts[0])
        if isinstance(out, dict):
            return out
    raise MCPError("tool result has no structured content")


class MCPClient:
    def __init__(self, url: str, token: str) -> None:
        self.url = url
        self.token = token
        self.session = ""
        self._ids = itertools.count(1)

    def _post(self, message: Mapping[str, Any]) -> tuple[str, str, Mapping[str, str]]:
        headers = {
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
            "Authorization": f"Bearer {self.token}",
        }
        if self.session:
            headers["Mcp-Session-Id"] = self.session
            headers["MCP-Protocol-Version"] = PROTOCOL_VERSION
        req = urllib.request.Request(
            self.url, data=json.dumps(message).encode(), method="POST", headers=headers
        )
        try:
            with urllib.request.urlopen(req, timeout=60) as resp:
                return (
                    resp.read().decode(),
                    resp.headers.get("Content-Type", ""),
                    dict(resp.headers.items()),
                )
        except urllib.error.HTTPError as exc:
            raise MCPError(f"HTTP {exc.code}: {exc.read().decode()}") from None

    def request(self, method: str, params: Mapping[str, Any]) -> dict[str, Any]:
        rid = next(self._ids)
        body, ctype, headers = self._post(
            {"jsonrpc": "2.0", "id": rid, "method": method, "params": dict(params)}
        )
        for k, v in headers.items():
            if k.lower() == "mcp-session-id":
                self.session = v
        return reply_for(body, ctype, rid)

    def initialize(self) -> dict[str, Any]:
        resp = self.request(
            "initialize",
            {
                "protocolVersion": PROTOCOL_VERSION,
                "capabilities": {},
                "clientInfo": {"name": "ajs-e2e", "version": "0"},
            },
        )
        if "error" in resp:
            raise MCPError(f"initialize: {resp['error']}")
        self._post({"jsonrpc": "2.0", "method": "notifications/initialized"})
        result: dict[str, Any] = resp.get("result", {})
        return result

    def call(self, tool: str, arguments: Mapping[str, Any]) -> dict[str, Any]:
        return tool_result(self.request("tools/call", {"name": tool, "arguments": dict(arguments)}))
