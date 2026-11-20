import math
from typing import Any

import pytest

from ajs import runtime
from ajs.runtime import OutputError, TaskInput


def payload(**over: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "namespace_id": "ns-1",
        "run_id": "run-1",
        "job_version_id": "v-1",
        "task_id": "fetch",
        "item_index": None,
        "attempt": 1,
        "kind": "python",
        "function": "jobs:fetch",
        "args": {"url": "https://example.test/a"},
        "idempotency_mode": "idempotent",
    }
    base.update(over)
    return base


def test_task_input_from_payload() -> None:
    t = TaskInput.from_payload(payload(item_index=3, attempt=2, config={"model": "stub"}))
    assert t.run_id == "run-1"
    assert t.item_index == 3
    assert t.attempt == 2
    assert t.args == {"url": "https://example.test/a"}
    assert t.config == {"model": "stub"}
    assert t.idempotency_key == ""


@pytest.mark.parametrize(
    "bad",
    [
        {"run_id": ""},
        {"task_id": 5},
        {"item_index": -1},
        {"item_index": True},
        {"attempt": 0},
        {"args": [1]},
        {"idempotency_mode": "sometimes"},
        {"function": None},
    ],
)
def test_task_input_rejects(bad: dict[str, Any]) -> None:
    with pytest.raises(ValueError):
        TaskInput.from_payload(payload(**bad))


@pytest.mark.parametrize(
    ("over", "want"),
    [
        ({}, "run-1:fetch"),
        ({"item_index": 2}, "run-1:fetch:2"),
        ({"idempotency_mode": "not_idempotent"}, "run-1:fetch"),
        ({"idempotency_mode": "keyed", "idempotency_key": "order-7"}, "order-7"),
        ({"idempotency_mode": "keyed", "idempotency_key": "order-7", "attempt": 3}, "order-7"),
    ],
)
def test_idempotency_key(over: dict[str, Any], want: str) -> None:
    assert runtime.idempotency_key(TaskInput.from_payload(payload(**over))) == want


def test_idempotency_key_is_stable_across_attempts() -> None:
    keys = {runtime.idempotency_key(TaskInput.from_payload(payload(attempt=a))) for a in (1, 2, 5)}
    assert keys == {"run-1:fetch"}


@pytest.mark.parametrize(
    ("timeout", "want"),
    [
        (None, None),
        (0, None),
        (30.0, 7.5),
        (1.0, 0.25),
        (0.3, 0.075),
        (0.1, 0.05),
        (0.04, 0.02),
    ],
)
def test_heartbeat_interval(timeout: float | None, want: float | None) -> None:
    got = runtime.heartbeat_interval(timeout)
    if want is None:
        assert got is None
        return
    assert got is not None
    assert math.isclose(got, want)
    assert timeout is not None and got < timeout


def test_heartbeat_interval_leaves_room_for_sdk_throttling() -> None:
    # The SDK may hold a heartbeat back for up to 0.8 x timeout.
    for timeout in (0.2, 0.3, 1.0, 10.0, 120.0):
        got = runtime.heartbeat_interval(timeout)
        assert got is not None
        assert got <= 0.25 * timeout or got <= runtime.MIN_HEARTBEAT_INTERVAL


@pytest.mark.parametrize(
    ("result", "want"),
    [
        (None, {}),
        ({}, {}),
        ({"text": "hi", "n": 2, "items": (1, 2)}, {"text": "hi", "n": 2, "items": [1, 2]}),
        ({"nested": {"ok": True, "none": None}}, {"nested": {"ok": True, "none": None}}),
    ],
)
def test_encode_outputs(result: object, want: dict[str, Any]) -> None:
    assert runtime.encode_outputs(result) == want


@pytest.mark.parametrize(
    ("result", "error_type"),
    [
        ("text", runtime.INVALID_OUTPUT),
        ([1, 2], runtime.INVALID_OUTPUT),
        ({1: "x"}, runtime.INVALID_OUTPUT),
        ({"x": object()}, runtime.INVALID_OUTPUT),
        ({"x": float("nan")}, runtime.INVALID_OUTPUT),
        ({"x": "y" * 100}, runtime.OUTPUT_TOO_LARGE),
    ],
)
def test_encode_outputs_refuses(result: object, error_type: str) -> None:
    with pytest.raises(OutputError) as info:
        runtime.encode_outputs(result, limit=50)
    assert info.value.error_type == error_type


def test_output_too_large_message_is_clear() -> None:
    with pytest.raises(OutputError) as info:
        runtime.encode_outputs({"blob": "é" * 100}, limit=100)
    msg = str(info.value)
    assert "211 bytes" in msg
    assert "limit of 100 bytes" in msg


def test_output_limit_counts_utf8_bytes() -> None:
    assert runtime.encode_outputs({"a": "é"}, limit=len('{"a":"é"}'.encode())) == {"a": "é"}


def test_error_message() -> None:
    assert runtime.error_message(ValueError("bad url")) == "ValueError: bad url"
    assert runtime.error_message(KeyError()) == "KeyError"
    long = runtime.error_message(RuntimeError("x" * 5000))
    assert len(long) == runtime.MAX_ERROR_MESSAGE
    assert long.endswith("...")


def test_task_row_id() -> None:
    assert runtime.task_row_id("fetch", None) == "fetch"
    assert runtime.task_row_id("fetch", 0) == "fetch[0]"


def test_current_task() -> None:
    with pytest.raises(RuntimeError):
        runtime.current_task()
    beats: list[tuple[object, ...]] = []
    t = TaskInput.from_payload(payload(item_index=1, attempt=2))
    ctx = runtime.TaskContext(t, runtime.idempotency_key(t), _heartbeat=lambda *d: beats.append(d))
    token = runtime.set_current(ctx)
    try:
        got = runtime.current_task()
        assert got is ctx
        assert got.idempotency_key == "run-1:fetch:1"
        assert got.log_identity == runtime.LogIdentity("run-1", "fetch", 1, 2)
        got.heartbeat("half way")
        assert beats == [("half way",)]
        assert not got.cancelled.is_set()
    finally:
        runtime.reset_current(token)
    assert runtime.current_task_or_none() is None
