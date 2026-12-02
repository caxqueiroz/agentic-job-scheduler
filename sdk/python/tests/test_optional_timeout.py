"""Optional tasks and the run timeout (read by the orchestrator)."""

from __future__ import annotations

from collections.abc import Callable
from datetime import timedelta
from typing import Any

import pytest

import ajs


def _noop(**kwargs: object) -> None:
    raise AssertionError("task functions must not run while a spec is built")


def build(body: Callable[[], object], **settings: Any) -> dict[str, Any]:
    return ajs.spec_from_job(ajs.Job(body, name="t", **settings)).to_dict()


def test_optional_task_is_written_only_when_true() -> None:
    plain = ajs.task(id="plain")(_noop)
    maybe = ajs.task(id="maybe", optional=True)(_noop)
    spec = build(lambda: (plain(), maybe()))
    by_id = {t["id"]: t for t in spec["tasks"]}
    assert by_id["maybe"]["optional"] is True
    assert "optional" not in by_id["plain"]


def test_optional_false_keeps_the_version() -> None:
    a = ajs.task(id="a")(_noop)
    b = ajs.task(id="a", optional=False)(_noop)
    assert build(lambda: a())["version"] == build(lambda: b())["version"]


def test_llm_and_tool_tasks_take_optional() -> None:
    llm = ajs.llm_task(id="llm", optional=True)(_noop)
    tool = ajs.tool_task(id="tool", idempotency="idempotent", optional=True)(_noop)
    spec = build(lambda: (llm(), tool()))
    assert all(t["optional"] is True for t in spec["tasks"])


def test_optional_must_be_a_bool() -> None:
    bad = ajs.Task(_noop, task_id="bad", optional="yes")
    with pytest.raises(ajs.SpecError, match="optional must be True or False"):
        build(lambda: bad())


def test_approval_cannot_be_optional() -> None:
    gate = ajs.Task(None, task_id="gate", kind="approval", config={"message": "ok?"}, optional=True)
    with pytest.raises(ajs.SpecError, match="approval tasks cannot be optional"):
        build(lambda: gate())


@pytest.mark.parametrize(
    ("value", "expected"),
    [(90, "90s"), (timedelta(minutes=5), "300s"), (1.5, "1.500s")],
)
def test_run_timeout_is_a_duration(value: object, expected: str) -> None:
    t = ajs.task(id="t")(_noop)
    assert build(lambda: t(), run_timeout=value)["runTimeout"] == expected


def test_run_timeout_unset_is_omitted() -> None:
    t = ajs.task(id="t")(_noop)
    assert "runTimeout" not in build(lambda: t())


@pytest.mark.parametrize("value", [0, -1])
def test_run_timeout_must_be_positive(value: int) -> None:
    t = ajs.task(id="t")(_noop)
    with pytest.raises(ajs.SpecError, match="run_timeout"):
        build(lambda: t(), run_timeout=value)


def test_job_decorator_takes_run_timeout() -> None:
    t = ajs.task(id="t")(_noop)

    @ajs.job(name="timed", run_timeout=30)
    def timed() -> None:
        t()

    assert ajs.spec_from_job(timed).to_dict()["runTimeout"] == "30s"


@pytest.mark.parametrize(("value", "expected"), [(1800, "1800s"), (timedelta(minutes=30), "1800s")])
def test_late_after_is_a_duration(value: object, expected: str) -> None:
    t = ajs.task(id="t")(_noop)
    assert build(lambda: t(), late_after=value)["lateAfter"] == expected
    assert "lateAfter" not in build(lambda: t())
