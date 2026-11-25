"""The task worker: runs the task functions of a job module as Temporal
activities.

Start it with ``ajs worker <module> [<module> ...]``. For every job in the
modules it asks
the API for the job's task queue (``WorkerService/GetTaskQueue``) and polls
that queue. Each task function is an activity named ``module:qualname``, as
in the job spec. An activity:

- calls the function with the task's arguments (job inputs and upstream
  outputs, bound by the orchestrator); sync functions run in a thread;
- heartbeats while it runs, at a quarter of the task's heartbeat timeout;
- refuses outputs that are not a JSON object or are larger than
  ``AJS_MAX_OUTPUT_BYTES``, without retry;
- turns an exception into an application error whose type is the
  exception's class name, so the spec's ``non_retryable_errors`` apply;
- stores everything logged while it runs as the task attempt's log, through
  the API.

Configuration comes from the environment: ``AJS_API_URL``, ``AJS_API_TOKEN``
(never logged), ``TEMPORAL_ADDRESS``, ``TEMPORAL_NAMESPACE``,
``AJS_MAX_CONCURRENT_TASKS``, ``AJS_MAX_OUTPUT_BYTES``,
``AJS_LOG_FLUSH_TIMEOUT`` and ``LOG_LEVEL``.
"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
import json
import logging
import os
import signal
import sys
from collections import Counter
from collections.abc import Awaitable, Callable, Mapping, Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from datetime import timedelta
from types import ModuleType
from typing import Any

from temporalio import activity
from temporalio.client import Client as TemporalClient
from temporalio.client import Interceptor
from temporalio.exceptions import ApplicationError
from temporalio.runtime import Runtime
from temporalio.worker import Worker

from ajs import __version__, agent, runtime, telemetry
from ajs.api import APIError, Client
from ajs.builder import jobs_in, spec_from_job
from ajs.cli import import_job_module
from ajs.definition import run_body
from ajs.errors import SafeError, SpecError
from ajs.logship import APITransport, LogShipper, TaskLogRouter

SERVICE = "python-worker"
INVALID_TASK_INPUT = "InvalidTaskInput"

type TaskFunction = Callable[..., Any]
type Activity = Callable[[dict[str, Any]], Awaitable[dict[str, Any]]]


class JSONFormatter(logging.Formatter):
    """Formats records as one JSON object per line, like the Go services."""

    def format(self, record: logging.LogRecord) -> str:
        entry: dict[str, object] = {
            "time": self.formatTime(record, "%Y-%m-%dT%H:%M:%S%z"),
            "level": record.levelname,
            "msg": record.getMessage(),
            "service": SERVICE,
        }
        extra = getattr(record, "fields", None)
        if isinstance(extra, dict):
            entry.update(extra)
        return json.dumps(entry, default=str)


def configure_logging(level: str | None = None) -> logging.Logger:
    """Return the worker logger writing JSON lines to stdout."""
    logger = logging.getLogger("ajs.worker")
    logger.handlers.clear()
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(JSONFormatter())
    logger.addHandler(handler)
    logger.setLevel((level or "INFO").upper())
    logger.propagate = False
    return logger


@dataclass(frozen=True)
class Config:
    """The worker's settings. Build it with :meth:`from_env`."""

    module: str
    #: More job modules served by the same worker, after ``module``.
    extra_modules: tuple[str, ...] = ()
    temporal_address: str = "localhost:7233"
    temporal_namespace: str = "default"
    api_url: str = ""
    api_token: str = field(default="", repr=False)
    #: Poll this queue for every job instead of asking the API.
    task_queue: str = ""
    max_concurrent: int = 16
    max_output_bytes: int = runtime.DEFAULT_MAX_OUTPUT_BYTES
    log_flush_timeout: float = 2.0
    log_close_timeout: float = 5.0
    shutdown_timeout: float = 10.0
    #: Serve Temporal's Prometheus metrics on this port; None: no endpoint.
    metrics_port: int | None = None

    @property
    def modules(self) -> tuple[str, ...]:
        """Every job module the worker serves, in order."""
        return (self.module, *self.extra_modules)

    @classmethod
    def from_env(
        cls,
        module: str,
        *,
        extra_modules: Sequence[str] = (),
        task_queue: str = "",
        env: Mapping[str, str] | None = None,
    ) -> Config:
        """Read settings from ``env`` (default ``os.environ``).

        Raises ``ValueError`` for an invalid value.
        """
        e = os.environ if env is None else env
        cfg = cls(
            module=module,
            extra_modules=tuple(extra_modules),
            temporal_address=e.get("TEMPORAL_ADDRESS") or "localhost:7233",
            temporal_namespace=e.get("TEMPORAL_NAMESPACE") or "default",
            api_url=e.get("AJS_API_URL", ""),
            api_token=e.get("AJS_API_TOKEN", ""),
            task_queue=task_queue,
            max_concurrent=_positive_int(e, "AJS_MAX_CONCURRENT_TASKS", 16),
            max_output_bytes=_positive_int(
                e, "AJS_MAX_OUTPUT_BYTES", runtime.DEFAULT_MAX_OUTPUT_BYTES
            ),
            log_flush_timeout=_seconds(e, "AJS_LOG_FLUSH_TIMEOUT", 2.0),
            metrics_port=_port(e, "AJS_METRICS_PORT"),
        )
        if not cfg.task_queue and not cfg.api_url:
            raise ValueError("set AJS_API_URL, or pass --task-queue")
        return cfg


def _positive_int(env: Mapping[str, str], name: str, default: int) -> int:
    raw = env.get(name)
    if not raw:
        return default
    try:
        value = int(raw)
    except ValueError:
        raise ValueError(f"{name} must be a positive integer, got {raw!r}") from None
    if value <= 0:
        raise ValueError(f"{name} must be a positive integer, got {raw!r}")
    return value


def _port(env: Mapping[str, str], name: str) -> int | None:
    port = _positive_int(env, name, 0) or None
    if port is not None and port > 65535:
        raise ValueError(f"{name} must be a port (1-65535), got {port}")
    return port


def _seconds(env: Mapping[str, str], name: str, default: float) -> float:
    raw = env.get(name)
    if not raw:
        return default
    try:
        value = float(raw.removesuffix("s"))
    except ValueError:
        raise ValueError(f"{name} must be a number of seconds, got {raw!r}") from None
    if value < 0:
        raise ValueError(f"{name} must not be negative, got {raw!r}")
    return value


@dataclass(frozen=True)
class JobFunctions:
    """A job's name and its task functions by activity name."""

    job: str
    functions: Mapping[str, TaskFunction]


def function_name(fn: TaskFunction) -> str:
    """Return the activity name of a task function: ``module:qualname``."""
    return f"{fn.__module__}:{fn.__qualname__}"


def load_jobs(module: ModuleType) -> list[JobFunctions]:
    """Build every job in ``module`` and collect its task functions.

    Building validates the job, so a worker never serves a job that could
    not be deployed. Approval tasks have no function and are left out.
    """
    jobs = []
    for job in jobs_in(module):
        spec = spec_from_job(job)
        functions: dict[str, TaskFunction] = {}
        for node in run_body(job).nodes:
            fn = node.task.fn
            if fn is not None:
                functions[function_name(fn)] = fn
        jobs.append(JobFunctions(spec.name, functions))
    if not jobs:
        raise SpecError([f"module {module.__name__!r} defines no job; decorate one with @ajs.job"])
    return jobs


def load_modules(names: Sequence[str]) -> list[JobFunctions]:
    """Import each job module in ``names`` and collect the jobs of all of them.

    A job name defined in more than one module is refused: the worker could
    not tell which functions to run for it.
    """
    jobs: list[JobFunctions] = []
    for name in names:
        jobs.extend(load_jobs(import_job_module(name)))
    counts = Counter(j.job for j in jobs)
    duplicates = sorted(name for name, n in counts.items() if n > 1)
    if duplicates:
        raise SpecError([f"job {d!r} is defined in more than one module" for d in duplicates])
    return jobs


async def _heartbeat_loop(interval: float, ctx: runtime.TaskContext | None = None) -> None:
    while True:
        await asyncio.sleep(interval)
        # The usage so far rides along, so a timed-out llm attempt still
        # reports the tokens it billed.
        activity.heartbeat(*(agent.heartbeat_details(ctx) if ctx is not None else ()))


async def run_task(
    fn: TaskFunction,
    task: runtime.TaskInput,
    *,
    heartbeat_timeout: float | None,
    max_output_bytes: int,
    shipper: LogShipper | None = None,
    log_flush_timeout: float = 2.0,
) -> dict[str, Any]:
    """Run one attempt of a task inside a Temporal activity."""
    loop = asyncio.get_running_loop()

    def heartbeat(*details: object) -> None:
        # Safe from the task's own thread: the call runs on the event loop,
        # in the activity's context (copied from the caller).
        loop.call_soon_threadsafe(activity.heartbeat, *details)

    ctx = runtime.TaskContext(task, runtime.idempotency_key(task), _heartbeat=heartbeat)
    token = runtime.set_current(ctx)
    interval = runtime.heartbeat_interval(heartbeat_timeout)
    beater = asyncio.create_task(_heartbeat_loop(interval, ctx)) if interval else None
    try:
        if inspect.iscoroutinefunction(fn):
            result = await fn(**task.args)
        else:
            result = await asyncio.to_thread(fn, **task.args)
        if task.kind in ("llm", "tool"):
            # May call a model provider or a tool: blocking I/O.
            result = await asyncio.to_thread(agent.finish, result, task, ctx)
        return agent.result(runtime.encode_outputs(result, max_output_bytes), task, ctx)
    except asyncio.CancelledError:
        ctx.cancelled.set()
        raise
    except runtime.OutputError as exc:
        ctx.logger.error("%s", exc)
        f = agent.failure(exc, ctx)
        raise ApplicationError(
            str(exc), *f.details, type=exc.error_type, non_retryable=True
        ) from None
    except ApplicationError as exc:
        # The task's own error: keep its message, type, retryability and
        # details, and add the usage of any model calls made before it.
        details = agent.with_usage(exc.details, ctx)
        if details is None:
            raise
        raise ApplicationError(
            exc.message,
            *details,
            type=exc.type,
            non_retryable=exc.non_retryable,
            next_retry_delay=exc.next_retry_delay,
        ) from exc
    except SafeError as exc:
        # Provider and tool failures: a safe message, no traceback, and no
        # cause chain that could carry a response body.
        f = agent.failure(exc, ctx)
        ctx.logger.error("task failed: %s", f.message)
        raise ApplicationError(
            f.message, *f.details, type=f.error_type, non_retryable=f.non_retryable
        ) from None
    except Exception as exc:
        ctx.logger.exception("task failed")
        f = agent.failure(exc, ctx)
        raise ApplicationError(f.message, *f.details, type=f.error_type) from exc
    finally:
        # Flush while the heartbeats go on: a slow or unavailable log API
        # must not make a finished task miss its heartbeat timeout.
        try:
            if shipper is not None:
                ident = ctx.log_identity
                await asyncio.to_thread(shipper.flush, ident, log_flush_timeout)
                shipper.finish(ident)
        finally:
            if beater is not None:
                beater.cancel()
            runtime.reset_current(token)


def make_activity(name: str, fn: TaskFunction, cfg: Config, shipper: LogShipper | None) -> Activity:
    """Return the activity named ``name`` that runs ``fn``."""

    async def task_activity(payload: dict[str, Any]) -> dict[str, Any]:
        try:
            task = runtime.TaskInput.from_payload(payload)
        except ValueError as exc:
            raise ApplicationError(str(exc), type=INVALID_TASK_INPUT, non_retryable=True) from None
        hb = activity.info().heartbeat_timeout
        return await run_task(
            fn,
            task,
            heartbeat_timeout=hb.total_seconds() if hb else None,
            max_output_bytes=cfg.max_output_bytes,
            shipper=shipper,
            log_flush_timeout=cfg.log_flush_timeout,
        )

    task_activity.__qualname__ = task_activity.__name__ = f"ajs_task_{fn.__name__}"
    defined: Activity = activity.defn(name=name)(task_activity)
    return defined


def queue_groups(
    jobs: list[JobFunctions], queues: Mapping[str, str]
) -> dict[str, dict[str, TaskFunction]]:
    """Group task functions by task queue (several jobs may share one).

    Queues of jobs without task functions (only approvals) are left out.
    """
    groups: dict[str, dict[str, TaskFunction]] = {}
    for job in jobs:
        if job.functions:
            groups.setdefault(queues[job.job], {}).update(job.functions)
    return groups


async def _wait(stop: asyncio.Event, seconds: float) -> bool:
    """Wait up to ``seconds``; return True if ``stop`` was set."""
    with contextlib.suppress(TimeoutError):
        await asyncio.wait_for(stop.wait(), seconds)
    return stop.is_set()


async def resolve_queues(
    jobs: list[JobFunctions],
    cfg: Config,
    api: Client | None,
    stop: asyncio.Event,
    logger: logging.Logger,
) -> dict[str, str] | None:
    """Return each job's task queue, retrying while the API is unavailable.

    None when stopped first. Raises :class:`APIError` when the API refuses
    the request (for example a token without scope run).
    """
    if cfg.task_queue:
        return {j.job: cfg.task_queue for j in jobs}
    if api is None:
        raise ValueError("set AJS_API_URL, or pass --task-queue")
    queues: dict[str, str] = {}
    for job in jobs:
        backoff = 1.0
        while job.job not in queues:
            try:
                queues[job.job] = await asyncio.to_thread(api.get_task_queue, job.job)
            except APIError as exc:
                if exc.permanent:
                    raise
                logger.warning(
                    "API not reachable; retrying",
                    extra={"fields": {"error": str(exc), "retry_in_s": backoff}},
                )
                if await _wait(stop, backoff):
                    return None
                backoff = min(backoff * 2, 30.0)
    return queues


async def connect_temporal(
    cfg: Config,
    stop: asyncio.Event,
    logger: logging.Logger,
    *,
    interceptors: Sequence[Interceptor] = (),
    runtime: Runtime | None = None,
) -> TemporalClient | None:
    """Connect to Temporal, retrying until it answers. None when stopped first.

    Interceptors on the client (tracing) also apply to its workers."""
    backoff = 1.0
    while True:
        try:
            return await TemporalClient.connect(
                cfg.temporal_address,
                namespace=cfg.temporal_namespace,
                interceptors=interceptors,
                runtime=runtime,
            )
        except Exception as exc:
            logger.warning(
                "Temporal not reachable; retrying",
                extra={"fields": {"error": str(exc), "retry_in_s": backoff}},
            )
            if await _wait(stop, backoff):
                return None
            backoff = min(backoff * 2, 30.0)


async def serve(cfg: Config, stop: asyncio.Event, logger: logging.Logger) -> int:
    """Run the worker until ``stop`` is set. Returns the exit code."""
    # Before the job modules load, so spans they open go to the scrubbing
    # exporter (a module's own tracer provider would not replace it).
    tracing = telemetry.setup_tracing("ajs-worker")
    try:
        return await _serve(cfg, stop, logger, tracing)
    finally:
        # After task logs were sent: an unreachable collector must not cost
        # them the container's stop grace period.
        if tracing is not None:
            await asyncio.to_thread(tracing.shutdown)


async def _serve(
    cfg: Config, stop: asyncio.Event, logger: logging.Logger, tracing: telemetry.Tracing | None
) -> int:
    jobs = load_modules(cfg.modules)
    api: Client | None = None
    shipper: LogShipper | None = None
    router: TaskLogRouter | None = None
    if cfg.api_url:
        if not cfg.api_token:
            raise ValueError("AJS_API_TOKEN is not set")
        api = Client(cfg.api_url, cfg.api_token)
        shipper = LogShipper(APITransport(api), logger=logger)
        shipper.start()
        router = TaskLogRouter(shipper)
        logging.getLogger().addHandler(router)
    try:
        queues = await resolve_queues(jobs, cfg, api, stop, logger)
        if queues is None:
            return 0
        client = await connect_temporal(
            cfg,
            stop,
            logger,
            interceptors=tracing.interceptors if tracing else (),
            runtime=telemetry.runtime_with_metrics(cfg.metrics_port),
        )
        if client is None:
            return 0
        groups = queue_groups(jobs, queues)
        workers = [
            Worker(
                client,
                task_queue=queue,
                activities=[make_activity(n, f, cfg, shipper) for n, f in sorted(fns.items())],
                max_concurrent_activities=cfg.max_concurrent,
                graceful_shutdown_timeout=timedelta(seconds=cfg.shutdown_timeout),
            )
            for queue, fns in sorted(groups.items())
        ]
        # Sync task functions run in this pool (asyncio.to_thread).
        asyncio.get_running_loop().set_default_executor(
            ThreadPoolExecutor(max_workers=cfg.max_concurrent * len(workers) + 4)
        )
        async with contextlib.AsyncExitStack() as stack:
            for w in workers:
                await stack.enter_async_context(w)
            logger.info(
                "worker started",
                extra={
                    "fields": {
                        "version": __version__,
                        "modules": list(cfg.modules),
                        "jobs": [j.job for j in jobs],
                        "task_queues": sorted(groups),
                        "activities": sum(len(f) for f in groups.values()),
                        "temporal_address": cfg.temporal_address,
                        "logs_to_api": shipper is not None,
                        "traces_exported": tracing is not None,
                        "metrics_port": cfg.metrics_port,
                    }
                },
            )
            await stop.wait()
            logger.info("stopping: waiting for running tasks")
        return 0
    finally:
        if router is not None:
            logging.getLogger().removeHandler(router)
        if shipper is not None:
            unsent = await asyncio.to_thread(shipper.close, cfg.log_close_timeout)
            if unsent:
                logger.warning(
                    "some task log lines were never stored",
                    extra={"fields": {"lines": unsent}},
                )


def run(cfg: Config, logger: logging.Logger) -> int:
    """Run the worker until SIGINT or SIGTERM."""

    async def main() -> int:
        stop = asyncio.Event()
        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            loop.add_signal_handler(sig, stop.set)
        return await serve(cfg, stop, logger)

    # Records logged by tasks reach the task log router on the root logger.
    logging.getLogger().setLevel(logger.level)
    try:
        return asyncio.run(main())
    except (SpecError, ValueError, ImportError, APIError) as exc:
        logger.error("worker failed to start", extra={"fields": {"error": str(exc)}})
        return 1


def main(argv: list[str] | None = None) -> int:
    """``ajs-worker <module>``: the same as ``ajs worker <module>``."""
    from ajs import cli

    return cli.main(["worker", *(sys.argv[1:] if argv is None else argv)])


if __name__ == "__main__":
    sys.exit(main())
