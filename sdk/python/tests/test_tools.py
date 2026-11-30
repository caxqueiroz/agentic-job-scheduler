"""Tool tasks: declared HTTP and MCP tools against a local fake server, with
argument validation, idempotency keys and error classification."""

from __future__ import annotations

import json
import os
import tempfile
import time
from pathlib import Path
from typing import Any

import pytest
from agentkit import (
    BODY_MARKER,
    SECRET_MARKER,
    assert_clean,
    assert_safe_exception,
    captured_logs,
    running,
    task_input,
)
from fakehttp import FakeServer, Reply, Seen

from ajs import agent, runtime, tools
from ajs.errors import (
    AgentConfigError,
    InvalidToolArguments,
    RateLimited,
    ToolError,
    ToolTimeout,
    UnknownTool,
)

AUTH_ENV = "AJS_TEST_SYNTH_TOOL_AUTH"
ARGS_SCHEMA = {"type": "object", "properties": {"draft": {"type": "string"}}, "required": ["draft"]}


def setup_function() -> None:
    os.environ[AUTH_ENV] = SECRET_MARKER


def teardown_function() -> None:
    os.environ.pop(AUTH_ENV, None)
    tools.configure(None)


def http_tool(url: str, **extra: object) -> tools.Tools:
    http = {"url": url, "headers_from_env": {"Authorization": AUTH_ENV}, "timeout": 2, **extra}
    return tools.Tools.from_mapping({"blog.publish": {"http": http, "input_schema": ARGS_SCHEMA}})


def tool_task(**kw: Any) -> runtime.TaskInput:
    return task_input("tool", config={"tool": "blog.publish"}, **kw)


def test_http_tool_call() -> None:
    with FakeServer(Reply(body={"url": "https://blog.example/post/1"})) as srv:
        tools.configure(http_tool(srv.url + "/publish"))
        task = tool_task()
        with running(task) as ctx:
            out = agent.finish({"draft": "synthetic"}, task, ctx)
    assert out == {"url": "https://blog.example/post/1"}
    seen = srv.seen[0]
    assert seen.path == "/publish" and seen.body == {"draft": "synthetic"}
    assert seen.headers["authorization"] == SECRET_MARKER
    assert seen.headers["idempotency-key"] == "00000000-0000-4000-8000-000000000002:draft"


@pytest.mark.parametrize("method", ["PUT", "PATCH", "put"])
def test_http_tool_uses_its_declared_method(method: str) -> None:
    with FakeServer(Reply(body={"ok": True})) as srv:
        tools.configure(http_tool(srv.url, method=method))
        task = tool_task()
        with running(task) as ctx:
            agent.finish({"draft": "x"}, task, ctx)
    assert srv.seen[0].method == method.upper()
    assert srv.seen[0].body == {"draft": "x"}


@pytest.mark.parametrize("method", ["GET", "DELETE", "HEAD"])
def test_http_methods_without_a_body_are_refused(method: str) -> None:
    with pytest.raises(AgentConfigError, match="method"):
        http_tool("http://127.0.0.1:9", method=method)


def test_unsupported_input_schema_is_refused_when_tools_load() -> None:
    entry = {"http": {"url": "http://127.0.0.1:9"}, "input_schema": {"$ref": "#/x"}}
    with pytest.raises(AgentConfigError, match="unsupported keywords"):
        tools.Tools.from_mapping({"t": entry})


def test_idempotency_key_is_stable_across_attempts_and_distinct_per_item() -> None:
    with FakeServer(Reply(503, {"error": "busy"}), Reply(body={"ok": True})) as srv:
        tools.configure(http_tool(srv.url, idempotency_header="X-Request-Key"))
        for attempt in (1, 2):
            task = tool_task(attempt=attempt)
            with running(task) as ctx:
                try:
                    agent.finish({"draft": "x"}, task, ctx)
                except ToolError as e:
                    assert attempt == 1 and e.retryable and e.status == 503
        for item in (0, 1):
            task = tool_task(item_index=item)
            with running(task) as ctx:
                agent.finish({"draft": "x"}, task, ctx)
        keyed = tool_task(idempotency_mode="keyed", idempotency_key="order-42")
        with running(keyed) as ctx:
            agent.finish({"draft": "x"}, keyed, ctx)
    keys = [s.headers["x-request-key"] for s in srv.seen]
    assert keys[0] == keys[1]  # a retry sends the same key
    assert keys[2] != keys[3] and keys[2].endswith(":0") and keys[3].endswith(":1")
    assert keys[4] == "order-42"


@pytest.mark.parametrize(
    ("reply", "error", "retryable"),
    [
        (Reply(400, {"error": BODY_MARKER}), ToolError, False),
        (Reply(500, {"error": BODY_MARKER}), ToolError, True),
        (Reply(429, {"error": BODY_MARKER}, {"Retry-After": "3"}), RateLimited, True),
        (Reply(200, f"<p>{BODY_MARKER}</p>", {"Content-Type": "text/html"}), ToolError, True),
        (Reply(200, {}, delay=3.0), ToolTimeout, True),
    ],
)
def test_http_tool_errors_are_classified(
    reply: Reply, error: type[Exception], retryable: bool
) -> None:
    with FakeServer(reply) as srv:
        tools.configure(http_tool(srv.url))
        task = tool_task()
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(error) as e:
                agent.finish({"draft": SECRET_MARKER}, task, ctx)
            f = agent.failure(e.value, ctx)
    assert f.non_retryable is (not retryable) and f.safe
    if error is RateLimited:
        assert f.details[0]["retry_after_s"] == 3
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


REDIRECTS = (301, 302, 303, 307, 308)


@pytest.mark.parametrize("status", REDIRECTS)
def test_redirects_to_another_origin_are_refused(status: int) -> None:
    # urllib would follow 301-303 with a GET that keeps the Authorization
    # header; the redirect target must never see a request.
    with FakeServer(Reply(body={"ok": True})) as elsewhere:
        target = elsewhere.url + "/collect"
        moved = Reply(status, {"moved": BODY_MARKER}, {"Location": target})
        with FakeServer(moved) as srv:
            tools.configure(http_tool(srv.url + "/publish"))
            task = tool_task()
            with captured_logs() as logs, running(task) as ctx:
                with pytest.raises(ToolError) as e:
                    agent.finish({"draft": "x"}, task, ctx)
                f = agent.failure(e.value, ctx)
    assert elsewhere.seen == []
    assert len(srv.seen) == 1
    assert "redirect refused" in str(e.value) and e.value.status == status
    assert f.non_retryable and f.safe
    assert elsewhere.url not in str(e.value) and elsewhere.url not in logs.getvalue()
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


def test_same_origin_redirect_is_refused() -> None:
    with FakeServer(Reply(302, None, {"Location": "/moved"})) as srv:
        tools.configure(http_tool(srv.url + "/publish"))
        task = tool_task()
        with running(task) as ctx, pytest.raises(ToolError) as e:
            agent.finish({"draft": "x"}, task, ctx)
    assert [s.path for s in srv.seen] == ["/publish"]
    assert "redirect refused" in str(e.value) and not e.value.retryable


def test_arguments_are_validated_before_calling() -> None:
    with FakeServer(Reply(body={})) as srv:
        tools.configure(http_tool(srv.url))
        task = tool_task()
        with running(task) as ctx:
            with pytest.raises(InvalidToolArguments) as e:
                agent.finish({"draft": 1, "secret": SECRET_MARKER}, task, ctx)
            with pytest.raises(InvalidToolArguments):
                agent.finish("not a dict", task, ctx)
    assert srv.seen == []
    assert "/draft: type" in str(e.value) and not e.value.retryable
    assert_safe_exception(e.value)


def test_secret_bearing_argument_keys_stay_out_of_errors_and_logs() -> None:
    # Arguments are a map whose keys are data, e.g. header names to values.
    schema = {"type": "object", "additionalProperties": {"type": "string"}}
    entry = {"http": {"url": "http://127.0.0.1:9"}, "input_schema": schema}
    tools.configure(tools.Tools.from_mapping({"blog.publish": entry}))
    task = tool_task()
    with captured_logs() as logs, running(task) as ctx:
        with pytest.raises(InvalidToolArguments) as e:
            agent.finish({SECRET_MARKER: 1}, task, ctx)
        f = agent.failure(e.value, ctx)
    assert "/*: type" in str(e.value)
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


def test_unknown_tool_and_missing_tool_setting() -> None:
    tools.configure(tools.Tools())
    task = tool_task()
    with running(task) as ctx, pytest.raises(UnknownTool):
        agent.finish({}, task, ctx)
    bare = task_input("tool", config={})
    with running(bare) as ctx, pytest.raises(AgentConfigError):
        agent.finish({}, bare, ctx)


def test_tools_file_and_config_errors() -> None:
    with tempfile.TemporaryDirectory() as d:
        p = Path(d) / "tools.json"
        mcp = {"url": "http://127.0.0.1:9/mcp", "tool": "search"}
        p.write_text(json.dumps({"s": {"mcp": mcp}}))
        t = tools.Tools.from_env({"AJS_TOOLS_FILE": str(p)}).get("s")
        assert t.kind == "mcp" and t.tool == "search" and SECRET_MARKER not in repr(t)
    assert tools.Tools.from_env({}).tools == {}
    for bad in (
        [],
        {"t": {}},
        {"t": {"http": {"url": "ftp://x"}}},
        {"t": {"http": {"url": "http://x", "timeout": 0}}},
        {"t": {"mcp": {"url": "http://x"}}},
        {"t": {"http": {"url": "http://x"}, "mcp": {"url": "http://x", "tool": "y"}}},
    ):
        with pytest.raises(AgentConfigError):
            tools.Tools.from_mapping(bad)
    os.environ.pop(AUTH_ENV)
    with FakeServer(Reply(body={})) as srv:
        tool = http_tool(srv.url).get("blog.publish")
        with pytest.raises(AgentConfigError):
            tools.call(tool, {"draft": "x"}, "k")
    assert srv.seen == []


def mcp_server(
    result: object = None, error: object = None, sse: bool = False, hold: float = 0.0
) -> FakeServer:
    def handle(seen: Seen) -> Reply:
        msg = seen.body
        if msg.get("method") == "notifications/initialized":
            return Reply(202, None)
        if msg.get("method") == "initialize":
            init = {"protocolVersion": tools.MCP_PROTOCOL_VERSION}
            return Reply(
                body={"jsonrpc": "2.0", "id": msg["id"], "result": init},
                headers={"Mcp-Session-Id": "session-1"},
            )
        reply: dict[str, object] = {"jsonrpc": "2.0", "id": msg["id"]}
        if error is not None:
            reply["error"] = error
        else:
            reply["result"] = result
        if sse:
            # A notification first, then the reply; with hold the stream
            # stays open afterwards, as streamable-HTTP servers may do.
            note = {"jsonrpc": "2.0", "method": "notifications/progress", "params": {}}
            stream = (
                f"event: message\ndata: {json.dumps(note)}\n\n"
                f"event: message\ndata: {json.dumps(reply)}\n\n"
            )
            sse_headers = {"Content-Type": "text/event-stream"}
            return Reply(body=stream, headers=sse_headers, hold=hold)
        return Reply(body=reply)

    return FakeServer(handler=handle)


def mcp_tools(url: str, **extra: object) -> tools.Tools:
    mcp = {"url": url + "/mcp", "tool": "publish", "timeout": 2, **extra}
    schema = {"type": "object", "required": ["draft"]}
    return tools.Tools.from_mapping({"blog.publish": {"mcp": mcp, "input_schema": schema}})


def test_mcp_tool_call() -> None:
    with mcp_server({"structuredContent": {"id": 7}, "content": []}) as srv:
        tools.configure(mcp_tools(srv.url, idempotency_argument="request_key"))
        task = tool_task(item_index=3)
        with running(task) as ctx:
            out = agent.finish({"draft": "x"}, task, ctx)
    assert out == {"id": 7}
    methods = [s.body["method"] for s in srv.seen]
    assert methods == ["initialize", "notifications/initialized", "tools/call"]
    call = srv.seen[2]
    key = "00000000-0000-4000-8000-000000000002:draft:3"
    assert call.body["params"]["name"] == "publish"
    assert call.body["params"]["_meta"] == {"idempotency_key": key}
    assert call.body["params"]["arguments"] == {"draft": "x", "request_key": key}
    assert call.headers["mcp-session-id"] == "session-1"


def test_mcp_sse_and_text_content() -> None:
    with mcp_server({"content": [{"type": "text", "text": "done"}]}, sse=True) as srv:
        tools.configure(mcp_tools(srv.url))
        task = tool_task()
        with running(task) as ctx:
            out = agent.finish({"draft": "x"}, task, ctx)
    assert out == {"content": [{"type": "text", "text": "done"}]}


def test_mcp_stream_left_open_after_the_reply_succeeds_at_once() -> None:
    # The tool's timeout is 2s; the server keeps the stream open for 10s.
    result = {"structuredContent": {"id": 9}}
    with mcp_server(result, sse=True, hold=10.0) as srv:
        tools.configure(mcp_tools(srv.url))
        task = tool_task()
        started = time.monotonic()
        with running(task) as ctx:
            out = agent.finish({"draft": "x"}, task, ctx)
        elapsed = time.monotonic() - started
    assert out == {"id": 9}
    assert elapsed < 1.5, elapsed


def test_mcp_stream_ending_without_a_reply_is_a_tool_error() -> None:
    def handle(seen: Seen) -> Reply:
        note = {"jsonrpc": "2.0", "method": "notifications/progress", "params": {}}
        stream = f"data: {json.dumps(note)}\n\n"
        return Reply(body=stream, headers={"Content-Type": "text/event-stream"})

    with FakeServer(handler=handle) as srv:
        tools.configure(mcp_tools(srv.url))
        task = tool_task()
        with running(task) as ctx, pytest.raises(ToolError, match="no JSON-RPC reply"):
            agent.finish({"draft": "x"}, task, ctx)


def test_mcp_redirect_is_refused() -> None:
    with FakeServer(Reply(body={"ok": True})) as elsewhere:
        moved = Reply(302, None, {"Location": elsewhere.url + "/mcp"})
        with FakeServer(moved) as srv:
            tools.configure(mcp_tools(srv.url))
            task = tool_task()
            with running(task) as ctx, pytest.raises(ToolError, match="redirect refused") as e:
                agent.finish({"draft": "x"}, task, ctx)
    assert elsewhere.seen == []
    assert [s.body["method"] for s in srv.seen] == ["initialize"]
    assert not e.value.retryable


TOOL_FAILED = {"isError": True, "content": [{"type": "text", "text": BODY_MARKER}]}
BAD_PARAMS = {"code": -32602, "message": BODY_MARKER}
RPC_RATE_LIMIT = {"code": 429, "message": BODY_MARKER, "data": {"retry_after": 4}}


@pytest.mark.parametrize(
    ("result", "error", "expected", "retryable"),
    [
        (TOOL_FAILED, None, ToolError, False),
        (None, BAD_PARAMS, ToolError, False),
        (None, RPC_RATE_LIMIT, RateLimited, True),
    ],
)
def test_mcp_errors(
    result: object, error: object, expected: type[Exception], retryable: bool
) -> None:
    with mcp_server(result, error) as srv:
        tools.configure(mcp_tools(srv.url))
        task = tool_task()
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(expected) as e:
                agent.finish({"draft": "x"}, task, ctx)
            f = agent.failure(e.value, ctx)
    assert f.non_retryable is (not retryable)
    if expected is RateLimited:
        assert f.details[0]["retry_after_s"] == 4
    assert_safe_exception(e.value)
    assert_clean(f.message, logs.getvalue())
