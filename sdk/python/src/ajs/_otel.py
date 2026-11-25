"""OpenTelemetry pieces of ajs.telemetry; imported only with the otel extra."""

from __future__ import annotations

import re
from collections.abc import Callable, Sequence

from opentelemetry import trace
from opentelemetry.exporter.otlp.proto.grpc.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.resources import SERVICE_NAME, Resource
from opentelemetry.sdk.trace import Event, ReadableSpan, TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor, SpanExporter, SpanExportResult
from opentelemetry.trace import Status, StatusCode
from temporalio.client import Interceptor
from temporalio.contrib.opentelemetry import TracingInterceptor

# A status description is "<Type>: <message>" when an exception set it.
_TYPE = re.compile(r"^[A-Za-z_][\w.]*$")


def _kind(description: str | None) -> str:
    head, sep, _ = (description or "").partition(": ")
    return head if sep and _TYPE.match(head) else "error"


def scrub_span(span: ReadableSpan) -> ReadableSpan:
    """A copy of ``span`` whose error status and exception events hold only
    the error's type."""
    status = span.status
    if status.status_code == StatusCode.ERROR:
        status = Status(StatusCode.ERROR, _kind(status.description))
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


def install(
    service: str, exporter: SpanExporter | None
) -> tuple[list[Interceptor], Callable[[], None]]:
    """Set the global tracer provider; return the Temporal interceptors."""
    provider = TracerProvider(resource=Resource.create({SERVICE_NAME: service}))
    provider.add_span_processor(
        BatchSpanProcessor(ScrubbingSpanExporter(exporter or OTLPSpanExporter()))
    )
    trace.set_tracer_provider(provider)
    interceptor = TracingInterceptor(provider.get_tracer("ajs"))
    return [interceptor], provider.shutdown
