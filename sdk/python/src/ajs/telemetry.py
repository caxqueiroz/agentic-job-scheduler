"""Traces and metrics for the Python workers.

Tracing needs the ``otel`` extra (``pip install 'ajs[otel]'``) and is on only
when ``OTEL_EXPORTER_OTLP_ENDPOINT`` (or the traces variant) is set, so
nothing leaves the host by default. Exported spans carry only the type of
an error, never its message or stack: task errors may hold secrets.
Metrics are Temporal's own, served by its runtime in Prometheus format.
"""

from __future__ import annotations

import importlib
import os
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from typing import TYPE_CHECKING

from temporalio.runtime import PrometheusConfig, Runtime, TelemetryConfig

if TYPE_CHECKING:
    from opentelemetry.sdk.trace.export import SpanExporter
    from temporalio.client import Interceptor

_ENDPOINT_VARS = ("OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")


@dataclass
class Tracing:
    """What a worker needs to trace its tasks."""

    #: Pass to ``Client.connect(interceptors=...)``.
    interceptors: Sequence[Interceptor]
    #: Flushes and stops span export.
    shutdown: Callable[[], None] = field(repr=False)


def setup_tracing(
    service: str,
    env: Mapping[str, str] | None = None,
    exporter: SpanExporter | None = None,
) -> Tracing | None:
    """Install a tracer provider that exports scrubbed spans over OTLP.

    Returns None when no OTLP endpoint is set (and no ``exporter`` is given,
    as tests do). Raises RuntimeError when an endpoint is set but the
    ``otel`` extra is not installed (a ValueError, so the workers report
    it as a startup error).
    """
    e = os.environ if env is None else env
    if exporter is None and not any(e.get(v) for v in _ENDPOINT_VARS):
        return None
    try:
        _otel = importlib.import_module("ajs._otel")
    except ImportError as exc:
        raise ValueError(
            f"tracing needs the otel extra: pip install 'ajs[otel]' (or unset {_ENDPOINT_VARS[0]})"
        ) from exc
    interceptors, shutdown = _otel.install(service, exporter)
    return Tracing(interceptors=interceptors, shutdown=shutdown)


def runtime_with_metrics(port: int | None) -> Runtime | None:
    """A Temporal runtime serving Prometheus ``/metrics`` on ``port``.

    None (the default runtime, no endpoint) when ``port`` is None.
    """
    if port is None:
        return None
    return Runtime(
        telemetry=TelemetryConfig(
            metrics=PrometheusConfig(bind_address=f"0.0.0.0:{port}", counters_total_suffix=True)
        )
    )
