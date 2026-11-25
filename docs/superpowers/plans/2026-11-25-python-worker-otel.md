# Python worker observability Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `ajs worker` and the explainer join the run's trace with scrubbed spans, and the worker serves Temporal's Prometheus metrics.

**Architecture:** A lazily importing `ajs.telemetry` module builds Temporal's `TracingInterceptor` over a global `TracerProvider` whose OTLP exporter is wrapped by `ScrubbingSpanExporter`, and a Temporal `Runtime` with `PrometheusConfig`. The worker and explainer pass both to `Client.connect`.

**Tech Stack:** Python 3.12, `temporalio` 1.36, `opentelemetry-api/sdk`, `opentelemetry-exporter-otlp-proto-grpc`, pytest, `uv`.

**Spec:** `docs/superpowers/specs/2026-11-25-python-worker-observability-design.md`

## Global Constraints

- OpenTelemetry packages only in the `otel` extra and the dev group; `import ajs` and `ajs worker` without the extra must work when no OTLP endpoint is set.
- Spans exported only when `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set.
- No exported span carries an error message, stack trace, task input or output.
- `AJS_METRICS_PORT` unset → no metrics endpoint (unchanged default); compose sets `9092` for the worker.
- `uv`, `ruff`, `mypy --strict`, `pytest`; synthetic data only; `uv.lock` updated (`uv lock`).

## Review Focus

1. An OTLP endpoint set but the extra missing: a clear startup error naming `ajs[otel]`, not an `ImportError` traceback. Pinned in Task 1.
2. A span ended with an exception from job code (not an `ApplicationError`): exported status says only the type. Pinned in Task 1.
3. A span with a non-exception event or an `OK` status: exported unchanged. Pinned in Task 1.
4. A task started by a run whose workflow had no trace header: the task still runs (no span parent). Pinned in Task 2 (the interceptor tolerates missing headers; covered by existing worker tests running with no interceptor plus the integration test's parented case).
5. `AJS_METRICS_PORT` invalid (not a positive int): `ValueError` at config time. Pinned in Task 2.

---

### Task 1: `ajs.telemetry`, scrubbing exporter, packaging

**Files:** Create `sdk/python/src/ajs/telemetry.py`, `sdk/python/tests/test_telemetry.py`; modify `sdk/python/pyproject.toml`, `sdk/python/uv.lock`.

**Interfaces (produces):**
- `class ScrubbingSpanExporter(SpanExporter)`: `__init__(self, inner: SpanExporter)`; `export(spans) -> SpanExportResult` passes scrubbed copies to `inner`; `shutdown()`, `force_flush()` delegate.
- `def scrub_span(span: ReadableSpan) -> ReadableSpan`: status description → type only (`"ToolError: x"` → `"ToolError"`; no `": "` → `"error"`; unset/OK untouched); `exception` events keep only `exception.type`.
- `@dataclass class Tracing: interceptors: list[Interceptor]; exported: bool; shutdown: Callable[[], None]`
- `def setup_tracing(service: str, env: Mapping[str, str] | None = None, exporter: SpanExporter | None = None) -> Tracing | None`: `None` when no endpoint and no `exporter`; `exporter` (tests) replaces OTLP. Raises `RuntimeError("tracing needs the otel extra: pip install 'ajs[otel]'")` when the endpoint is set and OpenTelemetry is not importable.
- `def runtime_with_metrics(port: int | None) -> Runtime | None`.

- [ ] Step 1: tests (`test_telemetry.py`), table-driven with `InMemorySpanExporter` wrapped by `ScrubbingSpanExporter` on a real `TracerProvider`:
  - span raising `ValueError("password=synthetic")` inside `start_as_current_span` (default `record_exception=True`) → status `ERROR`, description `"ValueError"`; one `exception` event with only `exception.type == "ValueError"`; `"synthetic"` in no exported field.
  - span with `set_status(Status(ERROR, "ToolError: token sk-synthetic"))` → description `"ToolError"`.
  - span with `add_event("checkpoint", {"n": 1})` and `OK` → unchanged.
  - `setup_tracing("x", env={})` → `None`; with `env={"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:1"}` and `opentelemetry` imports made to fail (monkeypatch `builtins.__import__` for `opentelemetry*`) → `RuntimeError` mentioning `ajs[otel]`.
  - `runtime_with_metrics(None) is None`; `runtime_with_metrics(0)`… skip binding in unit tests (Task 2 covers it).
- [ ] Step 2: `uv run pytest tests/test_telemetry.py` → FAIL (module missing).
- [ ] Step 3: implement; packaging: `[project.optional-dependencies] otel = ["opentelemetry-api>=1.26,<2", "opentelemetry-sdk>=1.26,<2", "opentelemetry-exporter-otlp-proto-grpc>=1.26,<2"]`, same three in the dev group; `uv lock`.
- [ ] Step 4: `uv run pytest tests/test_telemetry.py && uv run ruff check . && uv run mypy src` → PASS.
- [ ] Step 5: commit `feat(sdk): telemetry module that scrubs error text from exported spans`.

### Task 2: worker and explainer wiring, integration test

**Files:** modify `sdk/python/src/ajs/worker.py` (`Config.metrics_port`, `connect_temporal`, `serve`), `sdk/python/src/ajs/explainer.py` (`serve`); create `sdk/python/tests/test_tracing_integration.py`; modify `sdk/python/tests/test_worker.py` (config).

**Interfaces:** consumes Task 1. `Config.metrics_port: int | None` from `AJS_METRICS_PORT` (positive int, else `ValueError`). `connect_temporal(cfg, stop, logger, *, interceptors=(), runtime=None)`.

- [ ] Step 1: tests: config table (unset → `None`; `"9092"` → 9092; `"x"`/`"0"` → `ValueError`). Integration (`AJS_TEMPORAL=skip` skips; uses `WorkflowEnvironment.start_local`): `setup_tracing("t", exporter=mem)`; client with `tracing.interceptors`; a test workflow (sandbox-safe, in the test module) that executes an activity built with `worker.make_activity` for a task function that opens a span `job.step` and raises `ValueError("db password sk-synthetic-123")`; start it under span `test.parent`; after it fails: every span in `mem` has the parent's trace id; `job.step`'s parent is the `RunActivity:` span; no exported status/event/attribute contains `synthetic`. Also: with `metrics_port` set to a free port, `GET /metrics` on 127.0.0.1 returns 200 and a `temporal_` metric.
- [ ] Step 2: run → FAIL.
- [ ] Step 3: implement wiring; log `traces_exported`, `metrics_port` on "worker started"; `tracing.shutdown()` in `serve`'s `finally`. Explainer: tracing only.
- [ ] Step 4: `uv run pytest && uv run ruff check . ../../examples ../../deploy && uv run ruff format --check . ../../examples ../../deploy && uv run mypy src` → PASS.
- [ ] Step 5: commit `feat(worker): join the run's trace and serve Temporal metrics`.

### Task 3: image, compose, docs, PR

**Files:** `deploy/python-worker.Dockerfile` (`pip install --no-cache-dir '.[otel]'`), `deploy/compose.yaml` / `compose.test.yaml` (worker `AJS_METRICS_PORT: "9092"`, port `127.0.0.1:9092:9092` / `127.0.0.1::9092`), `deploy/smoke.sh` (wait for the worker's `/metrics` if it already waits for the worker; otherwise skip), docs (`docs/deploying.md`, `docs/orchestrator.md` Observability: Python tasks now join; `docs/running-locally.md` URL), `SPEC.md` "What's left".

- [ ] Step 1: `docker compose -f deploy/compose.yaml -f deploy/compose.test.yaml config -q`; `make test` (Go + Python) → PASS.
- [ ] Step 2: commit `build(deploy): worker image with tracing; worker metrics port`, then docs commit.
- [ ] Step 3: final review, push, PR, CI, merge (the user asked for merge after review and CI).
