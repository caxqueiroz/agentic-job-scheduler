import email.message
import io
import json
import logging
import threading
import time
import urllib.error
import urllib.request
from collections.abc import Sequence
from typing import Any

import pytest

from ajs import runtime
from ajs.api import APIError, Client
from ajs.logship import (
    APITransport,
    LogLine,
    LogShipper,
    TaskLogRouter,
    level_name,
    truncate_message,
)
from ajs.runtime import LogIdentity

A = LogIdentity("run-1", "map", 0, 1)
B = LogIdentity("run-1", "map", 1, 1)
PLAIN = LogIdentity("run-1", "fetch", None, 1)


class FakeTransport:
    """Records batches; fails while ``failing`` is set; sleeps ``delay`` per call."""

    def __init__(self, *, failing: bool = False, permanent: bool = False, delay: float = 0) -> None:
        self.failing = failing
        self.permanent = permanent
        self.delay = delay
        self.calls = 0
        self.batches: list[tuple[LogIdentity, list[LogLine]]] = []
        self.lock = threading.Lock()

    def append(self, ident: LogIdentity, lines: Sequence[LogLine]) -> None:
        with self.lock:
            self.calls += 1
        if self.delay:
            time.sleep(self.delay)
        if self.permanent:
            raise APIError("invalid", status=400, code="invalid_argument")
        if self.failing:
            raise APIError("unavailable", status=503, code="unavailable")
        with self.lock:
            self.batches.append((ident, list(lines)))

    def lines(self, ident: LogIdentity) -> list[LogLine]:
        with self.lock:
            return [line for i, batch in self.batches if i == ident for line in batch]


def shipper(transport: FakeTransport, **kw: Any) -> LogShipper:
    opts: dict[str, Any] = {"interval": 0.01, "initial_backoff": 0.01, "max_backoff": 0.05}
    opts.update(kw)
    s = LogShipper(transport, **opts)
    s.start()
    return s


def test_lines_arrive_in_order_per_attempt() -> None:
    t = FakeTransport()
    s = shipper(t)
    for i in range(20):
        s.emit(A, "info", f"a{i}")
        s.emit(B, "warn", f"b{i}")
    s.emit(PLAIN, "error", "plain")
    assert s.flush(A, 2) and s.flush(B, 2) and s.flush(PLAIN, 2)
    assert [(line.seq, line.message) for line in t.lines(A)] == [(i, f"a{i}") for i in range(20)]
    assert [line.seq for line in t.lines(B)] == list(range(20))
    assert {line.level for line in t.lines(B)} == {"warn"}
    assert [line.message for line in t.lines(PLAIN)] == ["plain"]
    assert s.close(1) == 0


def test_batches_are_bounded() -> None:
    t = FakeTransport()
    s = shipper(t, batch_lines=7, batch_bytes=10_000)
    for i in range(30):
        s.emit(A, "info", f"line {i}")
    assert s.flush(A, 2)
    assert max(len(batch) for _, batch in t.batches) <= 7
    assert len(t.lines(A)) == 30
    s.close(1)


def test_sustained_failure_is_bounded() -> None:
    t = FakeTransport(failing=True)
    s = shipper(t, max_lines=100, max_bytes=1 << 20)
    for i in range(1000):
        s.emit(A, "info", f"line {i}")
    # Memory stays at the cap: the oldest lines were dropped.
    assert s.pending() <= 100 + 1
    assert s.dropped_total >= 900
    # A task never waits longer than its flush timeout.
    start = time.monotonic()
    assert not s.flush(A, 0.2)
    assert time.monotonic() - start < 0.5
    # Shutdown is bounded too, and reports what was never sent.
    start = time.monotonic()
    unsent = s.close(0.2)
    assert time.monotonic() - start < 0.5
    assert unsent >= 1000 - 1
    assert t.calls >= 1


def test_sustained_failure_across_many_attempts_is_bounded() -> None:
    # A long outage while thousands of tasks run and end: neither lines nor
    # the bookkeeping per task attempt grow without limit.
    t = FakeTransport(failing=True)
    s = shipper(t, max_lines=100, max_finished=20)
    attempts = 3000
    for i in range(attempts):
        ident = LogIdentity("run-1", f"task-{i}", None, 1)
        s.emit(ident, "info", "first")
        s.emit(ident, "info", "second")
        s.finish(ident)
        # At most max_finished ended attempts, plus one batch in flight.
        assert s.tracked() <= 22, (i, s.tracked())
    assert s.pending() <= 100 + 2
    assert s.dropped_total >= 2 * attempts - 2 * 22
    assert s.close(0.1) >= 2 * attempts - 2


def test_ended_attempts_keep_their_lines_while_under_the_limit() -> None:
    t = FakeTransport(failing=True)
    s = shipper(t, max_finished=5)
    idents = [LogIdentity("run-1", f"task-{i}", None, 1) for i in range(5)]
    for ident in idents:
        s.emit(ident, "info", "kept")
        s.finish(ident)
    t.failing = False
    for ident in idents:
        assert s.flush(ident, 2)
        assert [line.message for line in t.lines(ident)] == ["kept"]
    assert s.tracked() == 0
    s.close(1)


def test_recovers_after_failures_and_reports_drops() -> None:
    t = FakeTransport(failing=True)
    s = shipper(t, max_lines=5)
    for i in range(8):
        s.emit(A, "info", f"line {i}")
    time.sleep(0.05)
    t.failing = False
    assert s.flush(A, 2)
    got = t.lines(A)
    messages = [line.message for line in got]
    # The newest lines survive, in order, with one line about the dropped ones.
    kept = [m for m in messages if m.startswith("line")]
    assert kept == [f"line {i}" for i in range(8 - len(kept), 8)]
    markers = [line for line in got if line.message.startswith("dropped")]
    assert markers and markers[0].level == "warn"
    assert sum(int(m.message.split()[1]) for m in markers) == 8 - len(kept)
    # Every line of the attempt has its own seq.
    assert len({line.seq for line in got}) == len(got)
    s.close(1)


def test_refused_lines_are_dropped_not_retried() -> None:
    t = FakeTransport(permanent=True)
    s = shipper(t)
    s.emit(A, "info", "x")
    assert s.flush(A, 1)
    assert s.dropped_total == 1
    assert t.calls == 1
    s.close(1)


def test_slow_transport_does_not_block_emit() -> None:
    t = FakeTransport(delay=0.3)
    s = shipper(t)
    s.emit(A, "info", "first")
    time.sleep(0.05)
    start = time.monotonic()
    for i in range(100):
        s.emit(A, "info", f"more {i}")
    assert time.monotonic() - start < 0.1
    assert not s.flush(A, 0.1)
    assert s.flush(A, 3)
    s.close(1)


def test_finish_forgets_an_attempt_once_sent() -> None:
    t = FakeTransport()
    s = shipper(t)
    s.emit(A, "info", "x")
    assert s.flush(A, 1)
    s.finish(A)
    s.emit(A, "info", "after")  # a new identity numbering starts at 0 again
    assert s.flush(A, 1)
    assert [line.seq for line in t.lines(A)] == [0, 0]
    s.close(1)


def test_truncate_message() -> None:
    assert truncate_message("short") == "short"
    long = truncate_message("é" * 10_000, limit=100)
    assert len(long.encode()) <= 100
    assert long.endswith("[truncated]")


@pytest.mark.parametrize(
    ("levelno", "want"),
    [(logging.DEBUG, "debug"), (logging.INFO, "info"), (logging.WARNING, "warn"), (50, "error")],
)
def test_level_name(levelno: int, want: str) -> None:
    assert level_name(levelno) == want


def test_router_sends_only_task_records() -> None:
    t = FakeTransport()
    s = shipper(t)
    router = TaskLogRouter(s)
    logger = logging.getLogger("tests.router")
    logger.addHandler(router)
    logger.setLevel(logging.DEBUG)
    logger.propagate = False
    temporal = logging.getLogger("temporalio.activity")
    temporal.addHandler(router)
    try:
        logger.info("outside any task")
        task = runtime.TaskInput.from_payload(
            {
                "namespace_id": "ns",
                "run_id": "run-1",
                "task_id": "map",
                "item_index": 1,
                "attempt": 1,
                "function": "m:f",
            }
        )
        token = runtime.set_current(runtime.TaskContext(task, runtime.idempotency_key(task)))
        try:
            logger.warning("inside %s", "task")
            temporal.warning("from temporal")
            try:
                raise ValueError("boom")
            except ValueError:
                logger.exception("failed")
        finally:
            runtime.reset_current(token)
        assert s.flush(B, 1)
    finally:
        logger.removeHandler(router)
        temporal.removeHandler(router)
    got = t.lines(B)
    assert [line.message.splitlines()[0] for line in got] == ["inside task", "failed"]
    assert got[0].level == "warn" and got[1].level == "error"
    assert "ValueError: boom" in got[1].message
    assert t.lines(A) == []
    s.close(1)


class FakeResponse:
    def __init__(self, body: bytes) -> None:
        self.body = body

    def read(self) -> bytes:
        return self.body

    def close(self) -> None:
        return None


def test_api_transport_request() -> None:
    seen: list[urllib.request.Request] = []

    def opener(req: urllib.request.Request, timeout: float) -> FakeResponse:
        assert timeout == 5.0
        seen.append(req)
        return FakeResponse(b'{"appended": 1}')

    transport = APITransport(Client("http://api.test/", "secret-token", opener=opener))
    transport.append(A, [LogLine(3, 0.5, "warn", "hello")])
    transport.append(PLAIN, [LogLine(0, 0, "info", "x")])
    req = seen[0]
    assert req.full_url == "http://api.test/ajs.v1.WorkerService/AppendTaskLogs"
    assert req.get_header("Authorization") == "Bearer secret-token"
    assert req.data is not None and isinstance(req.data, bytes)
    body = json.loads(req.data)
    assert body == {
        "runId": "run-1",
        "taskId": "map",
        "itemIndex": 0,
        "attempt": 1,
        "lines": [
            {
                "seq": "3",
                "time": "1970-01-01T00:00:00.500000Z",
                "level": "LOG_LEVEL_WARN",
                "message": "hello",
            }
        ],
    }
    assert seen[1].data is not None and isinstance(seen[1].data, bytes)
    assert "itemIndex" not in json.loads(seen[1].data)
    assert "secret-token" not in repr(transport)


@pytest.mark.parametrize(
    ("status", "permanent"),
    [
        (400, True),
        (401, True),
        (404, True),
        (408, False),
        (429, False),
        (500, False),
        (503, False),
    ],
)
def test_api_errors(status: int, permanent: bool) -> None:
    def opener(req: urllib.request.Request, timeout: float) -> FakeResponse:
        body = io.BytesIO(b'{"code": "x", "message": "nope"}')
        headers = email.message.Message()
        raise urllib.error.HTTPError(req.full_url, status, "err", headers, body)

    with pytest.raises(APIError) as info:
        Client("http://api.test", "t", opener=opener).get_task_queue("daily")
    assert info.value.permanent is permanent
    assert "nope" in str(info.value)


def test_api_network_error_is_retryable() -> None:
    def opener(req: urllib.request.Request, timeout: float) -> FakeResponse:
        raise urllib.error.URLError("connection refused")

    with pytest.raises(APIError) as info:
        Client("http://api.test", "t", opener=opener).get_task_queue("daily")
    assert not info.value.permanent


def test_get_task_queue() -> None:
    def opener(req: urllib.request.Request, timeout: float) -> FakeResponse:
        assert req.data is not None and isinstance(req.data, bytes)
        assert json.loads(req.data) == {"jobName": "daily"}
        return FakeResponse(b'{"taskQueue": "ajs.ns.daily"}')

    assert Client("http://api.test", "t", opener=opener).get_task_queue("daily") == "ajs.ns.daily"
