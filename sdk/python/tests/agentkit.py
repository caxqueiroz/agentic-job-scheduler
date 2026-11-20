"""Helpers for agent task tests: a task context and log capture."""

from __future__ import annotations

import contextlib
import io
import logging
from collections.abc import Iterator
from typing import Any

from ajs import runtime

#: Synthetic markers that must never appear in logs or errors.
PROMPT_MARKER = "SYNTH-PROMPT-7f3a"
SECRET_MARKER = "SYNTH-SECRET-91c2"
BODY_MARKER = "SYNTH-BODY-0d4e"
MARKERS = (PROMPT_MARKER, SECRET_MARKER, BODY_MARKER)


def task_input(
    kind: str = "llm",
    *,
    attempt: int = 1,
    item_index: int | None = None,
    config: dict[str, Any] | None = None,
    output_schema: dict[str, Any] | None = None,
    idempotency_mode: str = "idempotent",
    idempotency_key: str = "",
) -> runtime.TaskInput:
    return runtime.TaskInput(
        namespace_id="00000000-0000-4000-8000-000000000001",
        run_id="00000000-0000-4000-8000-000000000002",
        job_version_id="00000000-0000-4000-8000-000000000003",
        task_id="draft",
        item_index=item_index,
        attempt=attempt,
        kind=kind,
        function="jobs:draft",
        config=config if config is not None else {"model": "stub-model"},
        args={},
        idempotency_mode=idempotency_mode,
        idempotency_key=idempotency_key,
        output_schema=output_schema,
    )


@contextlib.contextmanager
def running(task: runtime.TaskInput) -> Iterator[runtime.TaskContext]:
    """Make a context for ``task`` the current task."""
    ctx = runtime.TaskContext(task, runtime.idempotency_key(task))
    token = runtime.set_current(ctx)
    try:
        yield ctx
    finally:
        runtime.reset_current(token)


@contextlib.contextmanager
def captured_logs() -> Iterator[io.StringIO]:
    """Capture every log record, at every level, as text with tracebacks."""
    buf = io.StringIO()
    handler = logging.StreamHandler(buf)
    handler.setLevel(logging.DEBUG)
    handler.setFormatter(logging.Formatter("%(levelname)s %(name)s %(message)s"))
    root = logging.getLogger()
    old = root.level
    root.addHandler(handler)
    root.setLevel(logging.DEBUG)
    try:
        yield buf
    finally:
        root.removeHandler(handler)
        root.setLevel(old)


def assert_clean(*texts: object) -> None:
    for t in texts:
        s = repr(t) if not isinstance(t, str) else t
        for m in MARKERS:
            assert m not in s, f"marker {m} leaked into {s[:200]!r}"


def assert_safe_exception(exc: BaseException) -> None:
    """The error, its details and its whole cause/context chain are clean."""
    e: BaseException | None = exc
    while e is not None:
        assert_clean(str(e), repr(e), repr(e.args))
        e = e.__cause__ or e.__context__
