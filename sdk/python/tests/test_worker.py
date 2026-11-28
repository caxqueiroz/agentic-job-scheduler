import asyncio
import dataclasses
import io
import json
import logging
import re
import sys
import threading
import time
from collections.abc import Callable, Sequence
from datetime import timedelta
from typing import Any

import pytest
from temporalio.exceptions import ApplicationError
from temporalio.testing import ActivityEnvironment

import ajs
from ajs import cli, runtime, worker
from ajs.api import APIError
from ajs.logship import LogLine, LogShipper, TaskLogRouter
from ajs.runtime import LogIdentity

CFG = worker.Config(module="tests", task_queue="q")


def payload(**over: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "namespace_id": "ns-1",
        "run_id": "run-1",
        "job_version_id": "v-1",
        "task_id": "t",
        "item_index": None,
        "attempt": 1,
        "kind": "python",
        "function": "tests:t",
        "args": {},
        "idempotency_mode": "idempotent",
    }
    base.update(over)
    return base


def env_with(heartbeat: float | None = None) -> tuple[ActivityEnvironment, list[tuple[Any, ...]]]:
    env = ActivityEnvironment()
    timeout = timedelta(seconds=heartbeat) if heartbeat else None
    env.info = dataclasses.replace(env.info, heartbeat_timeout=timeout)
    beats: list[tuple[Any, ...]] = []
    env.on_heartbeat = lambda *details: beats.append(details)
    return env, beats


def run(
    fn: Callable[..., Any],
    *,
    heartbeat: float | None = None,
    cfg: worker.Config = CFG,
    shipper: LogShipper | None = None,
    **over: Any,
) -> Any:
    env, _ = env_with(heartbeat)
    act = worker.make_activity("tests:t", fn, cfg, shipper)
    return asyncio.run(env.run(act, payload(**over)))


def add(a: int, b: int = 1) -> dict[str, int]:
    return {"sum": a + b}


async def add_async(a: int, b: int = 1) -> dict[str, int]:
    await asyncio.sleep(0)
    return {"sum": a + b}


@pytest.mark.parametrize("fn", [add, add_async])
def test_task_gets_its_args_and_returns_outputs(fn: Callable[..., Any]) -> None:
    assert run(fn, args={"a": 2, "b": 3}) == {"sum": 5}
    assert run(fn, args={"a": 2}) == {"sum": 3}


def test_no_outputs_is_an_empty_object() -> None:
    assert run(lambda: None) == {}


@pytest.mark.parametrize(
    ("fn", "error_type"),
    [
        (lambda: "not a dict", runtime.INVALID_OUTPUT),
        (lambda: {"x": object()}, runtime.INVALID_OUTPUT),
        (lambda: {"blob": "x" * 2000}, runtime.OUTPUT_TOO_LARGE),
    ],
)
def test_bad_outputs_fail_without_retry(fn: Callable[[], Any], error_type: str) -> None:
    cfg = dataclasses.replace(CFG, max_output_bytes=1000)
    with pytest.raises(ApplicationError) as info:
        run(fn, cfg=cfg)
    assert info.value.type == error_type
    assert info.value.non_retryable
    if error_type == runtime.OUTPUT_TOO_LARGE:
        assert "over the limit of 1000 bytes" in info.value.message


class RateLimitedError(Exception):
    pass


def test_exceptions_keep_their_type_and_message() -> None:
    def fail() -> None:
        raise RateLimitedError("synthetic rate limit")

    with pytest.raises(ApplicationError) as info:
        run(fail)
    assert info.value.type == "RateLimitedError"
    assert info.value.message == "RateLimitedError: synthetic rate limit"
    assert not info.value.non_retryable


def test_application_errors_pass_through() -> None:
    def fail() -> None:
        raise ApplicationError("stop", type="Final", non_retryable=True)

    with pytest.raises(ApplicationError) as info:
        run(fail)
    assert info.value.type == "Final"
    assert info.value.non_retryable


def test_invalid_task_input_fails_without_retry() -> None:
    with pytest.raises(ApplicationError) as info:
        run(add, attempt=0)
    assert info.value.type == worker.INVALID_TASK_INPUT
    assert info.value.non_retryable


def sleepy(seconds: float) -> dict[str, float]:
    time.sleep(seconds)
    return {"slept": seconds}


def count_heartbeats(timeout: float | None, seconds: float) -> int:
    env, beats = env_with(timeout)
    act = worker.make_activity("tests:t", sleepy, CFG, None)
    assert asyncio.run(env.run(act, payload(args={"seconds": seconds}))) == {"slept": seconds}
    return len(beats)


def test_long_task_heartbeats_below_a_subsecond_timeout() -> None:
    # 1.2 s of work with a 0.3 s heartbeat timeout: a heartbeat every 75 ms.
    n = count_heartbeats(0.3, 1.2)
    assert n >= 1.2 / 0.3, n


def test_no_heartbeat_timeout_means_no_heartbeats() -> None:
    assert count_heartbeats(None, 0.3) == 0


def test_shared_function_heartbeats_per_invocation() -> None:
    # One function, two tasks with different heartbeat timeouts.
    fast = count_heartbeats(0.2, 0.8)
    slow = count_heartbeats(1.6, 0.8)
    assert fast >= 10, fast
    assert slow <= 3, slow


class StalledTransport:
    """A log API that never answers in time."""

    def append(self, ident: LogIdentity, lines: Sequence[LogLine]) -> None:
        time.sleep(0.5)
        raise APIError("timed out")


def test_heartbeats_continue_while_logs_flush() -> None:
    # A task that succeeds quickly, a 0.3 s heartbeat timeout and a log API
    # that never answers: the 1 s log flush must not starve the heartbeats.
    shipper = LogShipper(StalledTransport(), interval=0.01, initial_backoff=0.05)
    shipper.start()
    router = TaskLogRouter(shipper)
    root = logging.getLogger()
    root.addHandler(router)
    old_level = root.level
    root.setLevel(logging.INFO)

    def quick() -> dict[str, str]:
        ajs.current_task().logger.info("done")
        return {"ok": "yes"}

    try:
        env, beats = env_with(0.3)
        cfg = dataclasses.replace(CFG, log_flush_timeout=1.0)
        act = worker.make_activity("tests:t", quick, cfg, shipper)
        start = time.monotonic()
        assert asyncio.run(env.run(act, payload())) == {"ok": "yes"}
        elapsed = time.monotonic() - start
    finally:
        root.removeHandler(router)
        root.setLevel(old_level)
        shipper.close(0.1)
    assert elapsed >= 0.9, elapsed  # it did wait for the flush
    # A heartbeat at least every 75 ms throughout the wait.
    assert len(beats) >= 0.9 / 0.075 - 2, len(beats)


def test_task_context() -> None:
    seen: dict[str, Any] = {}

    def inspect_ctx() -> None:
        ctx = ajs.current_task()
        seen.update(
            key=ctx.idempotency_key,
            item=ctx.item_index,
            attempt=ctx.attempt,
            mode=ctx.idempotency_mode,
            row=runtime.task_row_id(ctx.task_id, ctx.item_index),
        )
        ctx.heartbeat("progress")

    run(inspect_ctx, item_index=2, attempt=3)
    assert seen == {
        "key": "run-1:t:2",
        "item": 2,
        "attempt": 3,
        "mode": "idempotent",
        "row": "t[2]",
    }
    run(inspect_ctx, idempotency_mode="keyed", idempotency_key="order-7")
    assert seen["key"] == "order-7"
    assert runtime.current_task_or_none() is None


def test_cancel_reaches_sync_tasks() -> None:
    saw_cancel = threading.Event()

    def wait_for_cancel() -> None:
        if ajs.current_task().cancelled.wait(5):
            saw_cancel.set()

    async def scenario() -> None:
        env, _ = env_with(0.2)
        act = worker.make_activity("tests:t", wait_for_cancel, CFG, None)
        running = asyncio.ensure_future(env.run(act, payload()))
        await asyncio.sleep(0.2)
        env.cancel()
        with pytest.raises(asyncio.CancelledError):
            await running

    asyncio.run(scenario())
    assert saw_cancel.wait(2)


class FakeTransport:
    def __init__(self) -> None:
        self.batches: list[tuple[LogIdentity, list[LogLine]]] = []
        self.lock = threading.Lock()

    def append(self, ident: LogIdentity, lines: Sequence[LogLine]) -> None:
        with self.lock:
            self.batches.append((ident, list(lines)))


def test_task_logs_are_stored_per_attempt() -> None:
    transport = FakeTransport()
    shipper = LogShipper(transport, interval=0.01)
    shipper.start()
    router = TaskLogRouter(shipper)
    root = logging.getLogger()
    root.addHandler(router)
    old_level = root.level
    root.setLevel(logging.INFO)

    def chatty(word: str) -> dict[str, int]:
        ajs.current_task().logger.info("measuring %s", word)
        logging.getLogger("some.library").warning("library says hi")
        return {"n": len(word)}

    try:
        assert run(chatty, shipper=shipper, args={"word": "abc"}, item_index=1) == {"n": 3}
        assert run(chatty, shipper=shipper, args={"word": "de"}, item_index=0) == {"n": 2}
    finally:
        root.removeHandler(router)
        root.setLevel(old_level)
        shipper.close(1)
    by_item: dict[int | None, list[str]] = {}
    for ident, lines in transport.batches:
        assert (ident.run_id, ident.task_id, ident.attempt) == ("run-1", "t", 1)
        by_item.setdefault(ident.item_index, []).extend(line.message for line in lines)
    assert by_item == {
        1: ["measuring abc", "library says hi"],
        0: ["measuring de", "library says hi"],
    }


def test_load_jobs() -> None:
    e2e: Any = cli.import_job_module("examples.e2e")
    jobs = {j.job: j for j in worker.load_jobs(e2e)}
    assert sorted(jobs) == ["e2e_fail", "e2e_ok"]
    assert sorted(jobs["e2e_ok"].functions) == [
        "examples.e2e:measure",
        "examples.e2e:split",
        "examples.e2e:total",
    ]
    assert jobs["e2e_ok"].functions["examples.e2e:split"] is e2e.split.fn


def test_load_modules_serves_every_module() -> None:
    jobs = worker.load_modules(["examples.e2e", "examples.approval"])
    assert [j.job for j in jobs] == ["e2e_fail", "e2e_ok", "approval"]
    assert "examples.approval:write_draft" in jobs[2].functions


def test_event_tasks_have_no_function_to_serve() -> None:
    (job,) = worker.load_modules(["event_wait"])
    assert job.job == "event-wait"
    assert set(job.functions) == {"event_wait:report"}


def test_load_modules_refuses_a_job_in_two_modules() -> None:
    with pytest.raises(ajs.SpecError, match="'e2e_ok' is defined in more than one module"):
        worker.load_modules(["examples.e2e", "examples.e2e"])


def test_config_modules() -> None:
    env = {"AJS_API_URL": "http://api"}
    assert worker.Config.from_env("a", env=env).modules == ("a",)
    cfg = worker.Config.from_env("a", extra_modules=["b", "c"], env=env)
    assert cfg.modules == ("a", "b", "c")


def test_queue_groups_merge_jobs_on_one_queue() -> None:
    jobs = [
        worker.JobFunctions("a", {"m:f": add}),
        worker.JobFunctions("b", {"m:f": add, "m:g": add_async}),
        worker.JobFunctions("approvals_only", {}),
    ]
    queues = {"a": "q1", "b": "q1", "approvals_only": "q2"}
    want = {"q1": {"m:f": add, "m:g": add_async}}
    assert worker.queue_groups(jobs, queues) == want


@pytest.mark.parametrize(
    ("env", "want"),
    [
        (
            {"AJS_API_URL": "http://api:8080"},
            {"api_url": "http://api:8080", "max_concurrent": 16},
        ),
        (
            {
                "AJS_API_URL": "http://api",
                "AJS_MAX_OUTPUT_BYTES": "10",
                "AJS_LOG_FLUSH_TIMEOUT": "1s",
            },
            {"max_output_bytes": 10, "log_flush_timeout": 1.0},
        ),
        (
            {"AJS_API_URL": "http://api", "TEMPORAL_ADDRESS": "t:7233"},
            {"temporal_address": "t:7233", "metrics_port": None},
        ),
        ({"AJS_API_URL": "http://api", "AJS_METRICS_PORT": "9092"}, {"metrics_port": 9092}),
    ],
)
def test_config_from_env(env: dict[str, str], want: dict[str, Any]) -> None:
    cfg = worker.Config.from_env("jobs", env=env)
    for k, v in want.items():
        assert getattr(cfg, k) == v


@pytest.mark.parametrize(
    "env",
    [
        {},
        {"AJS_API_URL": "http://api", "AJS_MAX_CONCURRENT_TASKS": "0"},
        {"AJS_API_URL": "http://api", "AJS_METRICS_PORT": "x"},
        {"AJS_API_URL": "http://api", "AJS_METRICS_PORT": "0"},
        {"AJS_API_URL": "http://api", "AJS_METRICS_PORT": "70000"},
    ],
)
def test_config_from_env_rejects(env: dict[str, str]) -> None:
    with pytest.raises(ValueError):
        worker.Config.from_env("jobs", env=env)


def test_config_never_shows_the_token() -> None:
    cfg = worker.Config.from_env("jobs", env={"AJS_API_URL": "http://api", "AJS_API_TOKEN": "s3"})
    assert "s3" not in repr(cfg)


class FakeAPI:
    def __init__(self, failures: int, error: APIError) -> None:
        self.failures = failures
        self.error = error

    def get_task_queue(self, job: str) -> str:
        if self.failures:
            self.failures -= 1
            raise self.error
        return f"ajs.ns.{job}"


def test_resolve_queues() -> None:
    jobs = [worker.JobFunctions("a", {}), worker.JobFunctions("b", {})]
    logger = logging.getLogger("tests.resolve")

    async def resolve(api: Any, cfg: worker.Config = CFG) -> dict[str, str] | None:
        return await worker.resolve_queues(jobs, cfg, api, asyncio.Event(), logger)

    assert asyncio.run(resolve(None)) == {"a": "q", "b": "q"}
    no_queue = dataclasses.replace(CFG, task_queue="")
    api = FakeAPI(1, APIError("down", status=503))
    assert asyncio.run(resolve(api, no_queue)) == {"a": "ajs.ns.a", "b": "ajs.ns.b"}
    with pytest.raises(APIError):
        asyncio.run(resolve(FakeAPI(1, APIError("denied", status=403)), no_queue))


def test_cli_spec() -> None:
    out = io.StringIO()
    assert cli.main(["spec", "examples.e2e", "--job", "e2e_fail"], stdout=out) == 0
    spec = json.loads(out.getvalue())
    assert spec["name"] == "e2e_fail"
    assert spec["tasks"][0]["function"] == "examples.e2e:always_fails"
    assert cli.main(["spec", "examples.e2e"], stdout=io.StringIO()) == 1


def test_cli_worker_needs_api_or_queue(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("AJS_API_URL", raising=False)
    assert cli.main(["worker", "examples.e2e"]) == 2
    assert cli.main(["worker", "examples.e2e", "examples.approval"]) == 2


def test_cli_worker_passes_every_module(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[worker.Config] = []
    monkeypatch.setenv("AJS_API_URL", "http://api")
    monkeypatch.setattr(worker, "run", lambda cfg, logger: seen.append(cfg) or 0)
    assert cli.main(["worker", "examples.e2e", "examples.approval"]) == 0
    assert seen[0].modules == ("examples.e2e", "examples.approval")


def test_version_is_semver() -> None:
    assert re.fullmatch(r"\d+\.\d+\.\d+", ajs.__version__)


def test_configure_logging_level() -> None:
    logger = worker.configure_logging("debug")
    assert logger.level == logging.DEBUG


def test_run_without_the_otel_extra_fails_cleanly(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    # The endpoint is set but the extra is missing: one clear log line, exit 1.
    monkeypatch.setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
    monkeypatch.setitem(sys.modules, "ajs._otel", None)
    logger = logging.getLogger("ajs.worker.test")
    with caplog.at_level(logging.ERROR, logger="ajs.worker.test"):
        assert worker.run(worker.Config(module="no_such_module", task_queue="q"), logger) == 1
    (rec,) = [r for r in caplog.records if r.getMessage() == "worker failed to start"]
    assert "ajs[otel]" in str(getattr(rec, "fields", {}))
