"""A task's spans join the run's trace on a real Temporal dev server, and
no exported span carries its error text. Skipped with AJS_TEMPORAL=skip."""

from __future__ import annotations

import asyncio
import os
import socket
import urllib.request
import uuid
from collections.abc import Awaitable, Callable
from datetime import timedelta
from typing import Any

import pytest
from opentelemetry import trace
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
from temporalio import workflow
from temporalio.client import Client, WorkflowFailureError
from temporalio.common import RetryPolicy
from temporalio.testing import WorkflowEnvironment
from temporalio.worker import UnsandboxedWorkflowRunner, Worker

from ajs import telemetry, worker

pytestmark = pytest.mark.skipif(
    os.environ.get("AJS_TEMPORAL") == "skip", reason="AJS_TEMPORAL=skip"
)

SECRET = "sk-synthetic-123"


def failing_task() -> None:
    with trace.get_tracer("job").start_as_current_span("job.step"):
        raise ValueError(f"db password {SECRET} rejected")


@workflow.defn(name="TracedRun")
class TracedRun:
    @workflow.run
    async def run(self, payload: dict[str, Any]) -> None:
        await workflow.execute_activity(
            "tests:failing_task",
            payload,
            start_to_close_timeout=timedelta(seconds=30),
            retry_policy=RetryPolicy(maximum_attempts=1),
        )


async def _start_env() -> WorkflowEnvironment:
    try:
        # AJS_TEMPORAL_CLI: a local temporal binary, as for the Go tests.
        path = os.environ.get("AJS_TEMPORAL_CLI")
        return await WorkflowEnvironment.start_local(dev_server_existing_path=path)
    except Exception as exc:  # no dev server binary and no download
        if os.environ.get("AJS_REQUIRE_TEMPORAL") == "1":
            raise
        pytest.skip(f"Temporal dev server unavailable: {exc}")


def _with_env(body: Callable[[WorkflowEnvironment], Awaitable[None]]) -> None:
    async def main() -> None:
        env = await _start_env()
        try:
            await body(env)
        finally:
            await env.shutdown()

    asyncio.run(main())


def _payload() -> dict[str, Any]:
    return {
        "namespace_id": "ns-1",
        "run_id": "run-1",
        "job_version_id": "v-1",
        "task_id": "t",
        "item_index": None,
        "attempt": 1,
        "kind": "python",
        "function": "tests:failing_task",
        "args": {},
        "idempotency_mode": "idempotent",
    }


def _text(span: Any) -> str:
    parts = [str(span.status.description), str(dict(span.attributes or {}))]
    parts += [f"{e.name} {dict(e.attributes or {})}" for e in span.events]
    return " ".join(parts)


def test_task_spans_join_the_trace_scrubbed() -> None:
    _with_env(_task_spans_join_the_trace_scrubbed)


async def _task_spans_join_the_trace_scrubbed(env: WorkflowEnvironment) -> None:
    mem = InMemorySpanExporter()
    tracing = telemetry.setup_tracing("ajs-worker", exporter=mem)
    assert tracing is not None
    client = await Client.connect(
        env.client.service_client.config.target_host,
        namespace=env.client.namespace,
        interceptors=tracing.interceptors,
    )
    cfg = worker.Config(module="tests", task_queue="q")
    queue = f"traced-{uuid.uuid4()}"
    async with Worker(
        client,
        task_queue=queue,
        workflows=[TracedRun],
        activities=[worker.make_activity("tests:failing_task", failing_task, cfg, None)],
        workflow_runner=UnsandboxedWorkflowRunner(),
    ):
        with (
            trace.get_tracer("test").start_as_current_span("test.parent") as parent,
            pytest.raises(WorkflowFailureError),
        ):
            await client.execute_workflow(
                TracedRun.run, _payload(), id=f"traced-{uuid.uuid4()}", task_queue=queue
            )
    tracing.shutdown()

    spans = mem.get_finished_spans()
    names = [s.name for s in spans]
    trace_id = parent.get_span_context().trace_id
    for s in spans:
        assert s.context is not None and s.context.trace_id == trace_id, s.name
        assert SECRET not in _text(s), f"{s.name} leaks: {_text(s)}"
    by_name = {s.name: s for s in spans}
    run_activity = by_name.get("RunActivity:tests:failing_task")
    assert run_activity is not None, names
    step = by_name.get("job.step")
    assert step is not None, names
    assert step.parent is not None and run_activity.context is not None
    assert step.parent.span_id == run_activity.context.span_id
    assert run_activity.status.description == "ApplicationError"


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port: int = s.getsockname()[1]
        return port


def test_runtime_serves_temporal_metrics() -> None:
    _with_env(_runtime_serves_temporal_metrics)


async def _runtime_serves_temporal_metrics(env: WorkflowEnvironment) -> None:
    port = _free_port()
    runtime = telemetry.runtime_with_metrics(port)
    assert runtime is not None
    await Client.connect(
        env.client.service_client.config.target_host,
        namespace=env.client.namespace,
        runtime=runtime,
    )
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/metrics", timeout=5) as resp:
        body = resp.read().decode()
    assert resp.status == 200
    assert "temporal_" in body, body[:500]
