"""Tests for ajs.telemetry: what leaves the process in exported spans."""

from __future__ import annotations

import sys
from typing import Any

import pytest
from opentelemetry import trace
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
from opentelemetry.trace import Status, StatusCode

from ajs import telemetry
from ajs._otel import ScrubbingSpanExporter


def _exported(action: Any) -> Any:
    mem = InMemorySpanExporter()
    tp = TracerProvider()
    tp.add_span_processor(SimpleSpanProcessor(ScrubbingSpanExporter(mem)))
    action(tp.get_tracer("test"))
    tp.shutdown()
    (span,) = mem.get_finished_spans()
    return span


def _text(span: Any) -> str:
    parts = [str(span.status.description), str(dict(span.attributes or {}))]
    parts += [f"{e.name} {dict(e.attributes or {})}" for e in span.events]
    return " ".join(parts)


def _raises(tracer: Any) -> None:
    with pytest.raises(ValueError), tracer.start_as_current_span("job.step"):
        raise ValueError("password=synthetic")


def _status_with_message(tracer: Any) -> None:
    with tracer.start_as_current_span("RunActivity:jobs:a") as span:
        span.set_status(Status(StatusCode.ERROR, "ToolError: token sk-synthetic"))


def _ok_with_event(tracer: Any) -> None:
    with tracer.start_as_current_span("job.step") as span:
        span.add_event("checkpoint", {"n": 1})
        span.set_status(Status(StatusCode.OK))


@pytest.mark.parametrize(
    ("action", "code", "description", "exception_types"),
    [
        (_raises, StatusCode.ERROR, "ValueError", ["ValueError"]),
        # No exception of that type was recorded: the head is not kept.
        (_status_with_message, StatusCode.ERROR, "error", []),
        (_ok_with_event, StatusCode.OK, None, []),
    ],
    ids=["exception", "status message", "ok"],
)
def test_scrubbed_span(
    action: Any, code: StatusCode, description: str | None, exception_types: list[str]
) -> None:
    span = _exported(action)
    assert span.status.status_code == code
    assert span.status.description == description
    exceptions = [e for e in span.events if e.name == "exception"]
    assert [dict(e.attributes or {}) for e in exceptions] == [
        {"exception.type": t} for t in exception_types
    ]
    assert "synthetic" not in _text(span)


def test_other_events_pass_through() -> None:
    span = _exported(_ok_with_event)
    assert [(e.name, dict(e.attributes or {})) for e in span.events] == [("checkpoint", {"n": 1})]


def test_no_endpoint_no_tracing() -> None:
    assert telemetry.setup_tracing("ajs-worker", env={}) is None


def test_endpoint_without_extra(monkeypatch: pytest.MonkeyPatch) -> None:
    # As if the otel extra were not installed: the module cannot be imported.
    monkeypatch.setitem(sys.modules, "ajs._otel", None)
    with pytest.raises(ValueError, match=r"ajs\[otel\]"):
        telemetry.setup_tracing(
            "ajs-worker", env={"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:1"}
        )


def test_runtime_without_port() -> None:
    assert telemetry.runtime_with_metrics(None) is None


@pytest.mark.parametrize(
    ("description", "exception_type", "want"),
    [
        ("ValueError: password=synthetic", "ValueError", "ValueError"),
        ("ApplicationError: x", "temporalio.exceptions.ApplicationError", "ApplicationError"),
        ("password: x", None, "error"),
        ("hunter2: wrong password", None, "error"),
        ("AKIAIOSFODNN7EXAMPLE: denied", None, "error"),
        ("jane.doe: denied", "ValueError", "error"),
        ("no colon here", None, "error"),
    ],
)
def test_status_keeps_only_a_recorded_type(
    description: str, exception_type: str | None, want: str
) -> None:
    def action(tracer: Any) -> None:
        with tracer.start_as_current_span("job.step") as span:
            if exception_type:
                span.add_event("exception", {"exception.type": exception_type})
            span.set_status(Status(StatusCode.ERROR, description))

    span = _exported(action)
    assert span.status.description == want


def test_bounded_returns_within_its_timeout() -> None:
    import threading
    import time

    from ajs._otel import bounded

    release = threading.Event()
    start = time.monotonic()
    bounded(release.wait, 0.2)()
    assert time.monotonic() - start < 1.0
    release.set()


def _interceptor() -> Any:
    # Not install(): it sets the process-wide tracer provider, which can be
    # set only once (the integration test needs it).
    from ajs import _otel

    return _otel.tracing_interceptor(TracerProvider().get_tracer("t"))


def test_reads_the_go_side_trace_header() -> None:
    # The orchestrator's Go interceptor writes {"traceparent": ...} as a
    # json/plain payload under _tracer-data.
    from temporalio.converter import PayloadConverter

    trace_id, span_id = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
    payload = PayloadConverter.default.to_payloads([{"traceparent": f"00-{trace_id}-{span_id}-01"}])
    ctx = _interceptor()._context_from_headers({"_tracer-data": payload[0]})
    span_ctx = trace.get_current_span(ctx).get_span_context()
    assert format(span_ctx.trace_id, "032x") == trace_id
    assert format(span_ctx.span_id, "016x") == span_id


def test_no_trace_header_no_parent() -> None:
    assert _interceptor()._context_from_headers({}) is None


def test_baggage_does_not_travel() -> None:
    # As on the Go side: baggage is neither read from nor written to the
    # Temporal headers.
    from opentelemetry import baggage, context

    i = _interceptor()
    tracer = TracerProvider().get_tracer("t")
    token = context.attach(baggage.set_baggage("user.email", "someone@example.com"))
    try:
        with tracer.start_as_current_span("rpc"):
            carrier: dict[str, str] = {}
            i.text_map_propagator.inject(carrier)
    finally:
        context.detach(token)
    assert "traceparent" in carrier
    assert "baggage" not in carrier
    ctx = i.text_map_propagator.extract({"baggage": "user.email=someone%40example.com"})
    assert baggage.get_all(ctx) == {}
