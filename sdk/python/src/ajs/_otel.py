"""OpenTelemetry pieces of ajs.telemetry; imported only with the otel extra."""

from __future__ import annotations

import re
import threading
from collections.abc import Callable, Sequence

from opentelemetry import trace
from opentelemetry.exporter.otlp.proto.grpc.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.resources import SERVICE_NAME, Resource
from opentelemetry.sdk.trace import Event, ReadableSpan, TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor, SpanExporter, SpanExportResult
from opentelemetry.trace import Status, StatusCode
from opentelemetry.trace.propagation.tracecontext import TraceContextTextMapPropagator
from temporalio.client import Interceptor
from temporalio.contrib.opentelemetry import TracingInterceptor

# A status description is "<Type>: <message>" when an exception set it.
_TYPE = re.compile(r"^[A-Za-z_][\w.]*$")

# How long a worker waits at exit for spans to be sent.
SHUTDOWN_TIMEOUT_S = 3.0


def _kind(description: str | None, exception_types: Sequence[str]) -> str:
    """The type at the head of an error description, kept only when the
    span recorded an exception of that type (so text a job wrote before a
    colon, such as a user name, is never kept)."""
    head, sep, _ = (description or "").partition(": ")
    if sep and _TYPE.match(head):
        for t in exception_types:
            if t == head or t.endswith("." + head):
                return head
    return "error"


def scrub_span(span: ReadableSpan) -> ReadableSpan:
    """A copy of ``span`` whose error status and exception events hold only
    the error's type."""
    status = span.status
    if status.status_code == StatusCode.ERROR:
        types = [
            str((e.attributes or {}).get("exception.type", ""))
            for e in span.events
            if e.name == "exception"
        ]
        status = Status(StatusCode.ERROR, _kind(status.description, types))
    events = [
        Event(
            "exception",
            {"exception.type": str((e.attributes or {}).get("exception.type", "error"))},
            timestamp=e.timestamp,
        )
        if e.name == "exception"
        else e
        for e in span.events
    ]
    return ReadableSpan(
        name=span.name,
        context=span.context,
        parent=span.parent,
        resource=span.resource,
        attributes=span.attributes,
        events=events,
        links=span.links,
        kind=span.kind,
        status=status,
        start_time=span.start_time,
        end_time=span.end_time,
        instrumentation_scope=span.instrumentation_scope,
    )


class ScrubbingSpanExporter(SpanExporter):
    """Exports scrubbed copies of spans to ``inner``."""

    def __init__(self, inner: SpanExporter) -> None:
        self._inner = inner

    def export(self, spans: Sequence[ReadableSpan]) -> SpanExportResult:
        return self._inner.export([scrub_span(s) for s in spans])

    def shutdown(self) -> None:
        self._inner.shutdown()

    def force_flush(self, timeout_millis: int = 30000) -> bool:
        return self._inner.force_flush(timeout_millis)


def bounded(fn: Callable[[], object], timeout: float) -> Callable[[], None]:
    """``fn`` run in a daemon thread, waited for at most ``timeout`` seconds:
    an unreachable collector must not hold up a worker's shutdown."""

    def run() -> None:
        t = threading.Thread(target=fn, name="ajs-otel-shutdown", daemon=True)
        t.start()
        t.join(timeout)

    return run


def tracing_interceptor(tracer: trace.Tracer) -> TracingInterceptor:
    """Temporal's tracing interceptor carrying only the trace context. As on
    the Go side, baggage is off: a caller's baggage would reach job code and
    whatever it calls. This covers the client and activities, all the Python
    workers run; Temporal's workflow interceptor keeps its own propagator."""
    interceptor = TracingInterceptor(tracer)
    interceptor.text_map_propagator = TraceContextTextMapPropagator()
    return interceptor


def install(
    service: str, exporter: SpanExporter | None
) -> tuple[list[Interceptor], Callable[[], None]]:
    """Set the global tracer provider; return the Temporal interceptors."""
    # No atexit hook: it would wait for the exporter's own (10 s) timeout.
    provider = TracerProvider(
        resource=Resource.create({SERVICE_NAME: service}), shutdown_on_exit=False
    )
    provider.add_span_processor(
        BatchSpanProcessor(ScrubbingSpanExporter(exporter or OTLPSpanExporter()))
    )
    trace.set_tracer_provider(provider)
    interceptor = tracing_interceptor(provider.get_tracer("ajs"))
    return [interceptor], bounded(provider.shutdown, SHUTDOWN_TIMEOUT_S)
