"""The worker running llm and tool tasks: the result envelope, usage on
failures and in heartbeats, and no prompt or secret in any log.

The stub provider is the only provider used; tools are a local fake server.
"""

from __future__ import annotations

import asyncio
import dataclasses
import io
import logging
import threading
import time
from collections.abc import Callable, Sequence
from datetime import timedelta
from typing import Any

import pytest
from agentkit import BODY_MARKER, PROMPT_MARKER, SECRET_MARKER, assert_clean
from fakehttp import FakeServer, RawServer, Reply
from temporalio.exceptions import ApplicationError
from temporalio.testing import ActivityEnvironment

import ajs
from ajs import agent, llm, tools, worker
from ajs.logship import LogLine, LogShipper, TaskLogRouter
from ajs.runtime import LogIdentity
from ajs.usage import Price, PriceTable

CFG = worker.Config(module="tests", task_queue="q")
SCHEMA = {"type": "object", "properties": {"summary": {"type": "string"}}, "required": ["summary"]}


def payload(**over: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "namespace_id": "ns-1",
        "run_id": "run-1",
        "job_version_id": "v-1",
        "task_id": "t",
        "item_index": None,
        "attempt": 1,
        "kind": "llm",
        "function": "tests:t",
        "args": {},
        "config": {"model": "stub-model"},
        "idempotency_mode": "idempotent",
        "output_schema": SCHEMA,
    }
    base.update(over)
    return base


def run(
    fn: Callable[..., Any],
    *,
    heartbeat: float | None = None,
    shipper: LogShipper | None = None,
    beats: list[tuple[Any, ...]] | None = None,
    **over: Any,
) -> Any:
    env = ActivityEnvironment()
    timeout = timedelta(seconds=heartbeat) if heartbeat else None
    env.info = dataclasses.replace(env.info, heartbeat_timeout=timeout)
    if beats is not None:
        env.on_heartbeat = lambda *details: beats.append(details)
    act = worker.make_activity("tests:t", fn, CFG, shipper)
    return asyncio.run(env.run(act, payload(**over)))


def setup_function() -> None:
    prices = PriceTable({"stub-model": Price(37_500, 150_000)})
    llm.configure(llm.LLMConfig(llm.StubProvider(), prices))


def teardown_function() -> None:
    llm.configure(None)
    tools.configure(None)


def summarise(topic: str) -> ajs.Prompt:
    return ajs.Prompt(user=f"Summarise {topic} {PROMPT_MARKER}")


def test_llm_task_returns_outputs_and_usage() -> None:
    res = run(summarise, args={"topic": "x"})
    assert res["$ajs"] == 1 and res["outputs"] == {"summary": "stub"}
    assert res["usage"]["provider"] == "stub" and res["usage"]["cost_complete"] is True
    usage = res["usage"]
    assert usage["cost_pusd"] == usage["input_tokens"] * 37_500 + usage["output_tokens"] * 150_000


def test_python_tasks_keep_plain_outputs() -> None:
    assert run(lambda: {"a": 1}, kind="python", output_schema=None) == {"a": 1}


class FakeTransport:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.batches: list[tuple[LogIdentity, list[LogLine]]] = []

    def append(self, ident: LogIdentity, lines: Sequence[LogLine]) -> None:
        with self.lock:
            self.batches.append((ident, list(lines)))


def test_failed_llm_attempt_reports_usage_and_logs_nothing_secret() -> None:
    bad = f'{{"summary": 5, "x": "{BODY_MARKER}"}}'
    llm.configure(llm.LLMConfig(llm.StubProvider(responses=[bad])))
    transport = FakeTransport()
    shipper = LogShipper(transport, interval=0.01)
    shipper.start()
    router = TaskLogRouter(shipper)
    buf = io.StringIO()
    stream = logging.StreamHandler(buf)
    stream.setFormatter(worker.JSONFormatter())
    root = logging.getLogger()
    root.addHandler(router)
    root.addHandler(stream)
    old = root.level
    root.setLevel(logging.DEBUG)
    try:
        with pytest.raises(ApplicationError) as info:
            run(summarise, shipper=shipper, args={"topic": "x"})
    finally:
        root.removeHandler(router)
        root.removeHandler(stream)
        root.setLevel(old)
        shipper.close(1)
    err = info.value
    assert err.type == "InvalidModelOutput" and not err.non_retryable
    assert "/summary: type" in err.message
    usage = err.details[0][agent.USAGE_DETAILS_KEY]
    assert usage["input_tokens"] > 0 and len(usage["calls"]) == 1
    assert err.__cause__ is None
    shipped = [line.message for _, lines in transport.batches for line in lines]
    assert any("task failed" in m for m in shipped)
    assert "Traceback" not in buf.getvalue()
    assert_clean(err.message, repr(err.details), buf.getvalue(), shipped)


def test_task_raised_application_error_keeps_its_fields_and_gains_usage() -> None:
    def decide(topic: str) -> dict[str, str]:
        llm.complete("billed before the error")
        raise ApplicationError("stop here", "own detail", type="TaskDecided", non_retryable=True)

    with pytest.raises(ApplicationError) as info:
        run(decide, args={"topic": "x"})
    err = info.value
    assert err.message == "stop here" and err.type == "TaskDecided" and err.non_retryable
    assert err.details[0] == "own detail"
    assert err.details[-1][agent.USAGE_DETAILS_KEY]["input_tokens"] == 4


def test_task_raised_application_error_without_usage_is_unchanged() -> None:
    def fail() -> None:
        raise ApplicationError("stop", "d", type="Final", non_retryable=True)

    with pytest.raises(ApplicationError) as info:
        run(fail, kind="python", output_schema=None)
    assert tuple(info.value.details) == ("d",)


def test_timed_out_llm_attempt_heartbeats_its_usage() -> None:
    def slow(topic: str) -> ajs.Prompt:
        llm.complete("first call")
        time.sleep(0.5)
        return ajs.Prompt(user=topic)

    beats: list[tuple[Any, ...]] = []
    run(slow, heartbeat=0.2, beats=beats, args={"topic": "x"})
    with_usage = [b for b in beats if b and agent.USAGE_DETAILS_KEY in b[0]]
    assert with_usage, beats
    assert with_usage[-1][0][agent.USAGE_DETAILS_KEY]["calls"][0]["model"] == "stub-model"


def test_tool_task_calls_the_declared_tool() -> None:
    with FakeServer(Reply(body={"id": 1})) as srv:
        declared = {"blog.publish": {"http": {"url": srv.url}, "input_schema": {}}}
        tools.configure(tools.Tools.from_mapping(declared))
        res = run(
            lambda draft: {"draft": draft},
            kind="tool",
            config={"tool": "blog.publish"},
            output_schema=None,
            args={"draft": "synthetic"},
        )
    assert res == {"id": 1}
    assert srv.seen[0].headers["idempotency-key"] == "run-1:t"


def test_tool_rate_limit_is_retryable_with_its_delay() -> None:
    with FakeServer(Reply(429, {"e": BODY_MARKER}, {"Retry-After": "7"})) as srv:
        tools.configure(tools.Tools.from_mapping({"blog.publish": {"http": {"url": srv.url}}}))
        with pytest.raises(ApplicationError) as info:
            run(lambda: {}, kind="tool", config={"tool": "blog.publish"}, output_schema=None)
    assert info.value.type == "RateLimited" and not info.value.non_retryable
    assert info.value.details[0]["retry_after_s"] == 7
    assert_clean(info.value.message)


def test_malformed_tool_response_logs_nothing_secret() -> None:
    # The worker logs and indexes failures; a raw status line must not get through.
    raw = f"HTTP/1.1 SYNTH {SECRET_MARKER}\r\n\r\n".encode()
    buf = io.StringIO()
    stream = logging.StreamHandler(buf)
    root = logging.getLogger()
    old = root.level
    root.addHandler(stream)
    root.setLevel(logging.DEBUG)
    try:
        with RawServer(raw) as srv:
            tools.configure(tools.Tools.from_mapping({"blog.publish": {"http": {"url": srv.url}}}))
            with pytest.raises(ApplicationError) as info:
                run(lambda: {}, kind="tool", config={"tool": "blog.publish"}, output_schema=None)
    finally:
        root.removeHandler(stream)
        root.setLevel(old)
    err = info.value
    assert err.type == "ToolError" and not err.non_retryable and err.__cause__ is None
    assert "Traceback" not in buf.getvalue()
    assert_clean(err.message, repr(err.details), buf.getvalue())
