"""What a task sees while it runs on a worker: its context and the rules for
its outputs.

This module does not depend on Temporal, so its rules are easy to test. The
worker (``ajs.worker``) wires it to Temporal activities.
"""

from __future__ import annotations

import contextvars
import json
import logging
import threading
from collections.abc import Callable, Mapping
from dataclasses import dataclass, field
from typing import Any, Final

from .usage import UsageLedger

#: Default limit on the JSON encoding of a task's outputs. Temporal refuses
#: payloads over 2 MiB; outputs also travel through the run index.
DEFAULT_MAX_OUTPUT_BYTES: Final = 256 * 1024

#: Longest error message passed on to the run index.
MAX_ERROR_MESSAGE: Final = 2000

#: The heartbeat interval never goes below this, so a tiny timeout does not
#: turn into a busy loop. It always stays below the timeout itself.
MIN_HEARTBEAT_INTERVAL: Final = 0.05

#: Error types the worker raises for bad outputs. Both are final: retrying
#: the task gives the same outputs.
INVALID_OUTPUT: Final = "InvalidOutput"
OUTPUT_TOO_LARGE: Final = "OutputTooLarge"

IDEMPOTENCY_MODES: Final = ("idempotent", "not_idempotent", "keyed")


@dataclass(frozen=True)
class TaskInput:
    """The argument of every task activity, as the orchestrator sends it."""

    namespace_id: str
    run_id: str
    job_version_id: str
    task_id: str
    item_index: int | None
    attempt: int
    kind: str
    function: str
    config: Mapping[str, Any]
    args: Mapping[str, Any]
    idempotency_mode: str
    idempotency_key: str
    #: JSON Schema of the outputs object of an llm or tool task, if any.
    output_schema: Mapping[str, Any] | None = None

    @classmethod
    def from_payload(cls, payload: Mapping[str, Any]) -> TaskInput:
        """Decode the JSON object the orchestrator sends.

        Raises ``ValueError`` when a required field is missing or has the
        wrong type.
        """
        if not isinstance(payload, Mapping):
            raise ValueError(f"task input must be a JSON object, got {type(payload).__name__}")

        def text(name: str, required: bool = True) -> str:
            value = payload.get(name, "")
            if value is None:
                value = ""
            if not isinstance(value, str) or (required and not value):
                raise ValueError(f"task input field {name!r} must be a non-empty string")
            return value

        item = payload.get("item_index")
        if item is not None and (not isinstance(item, int) or isinstance(item, bool) or item < 0):
            raise ValueError("task input field 'item_index' must be null or a non-negative integer")
        attempt = payload.get("attempt", 1)
        if not isinstance(attempt, int) or isinstance(attempt, bool) or attempt < 1:
            raise ValueError("task input field 'attempt' must be a positive integer")
        args = payload.get("args") or {}
        config = payload.get("config") or {}
        if not isinstance(args, Mapping) or not isinstance(config, Mapping):
            raise ValueError("task input fields 'args' and 'config' must be JSON objects")
        mode = text("idempotency_mode", required=False) or "idempotent"
        if mode not in IDEMPOTENCY_MODES:
            raise ValueError(f"task input field 'idempotency_mode' is unknown: {mode!r}")
        schema = payload.get("output_schema")
        if schema is not None and not isinstance(schema, Mapping):
            raise ValueError("task input field 'output_schema' must be null or a JSON object")
        return cls(
            namespace_id=text("namespace_id"),
            run_id=text("run_id"),
            job_version_id=text("job_version_id", required=False),
            task_id=text("task_id"),
            item_index=item,
            attempt=attempt,
            kind=text("kind", required=False) or "python",
            function=text("function"),
            config=dict(config),
            args=dict(args),
            idempotency_mode=mode,
            idempotency_key=text("idempotency_key", required=False),
            output_schema=dict(schema) if schema is not None else None,
        )


def idempotency_key(task: TaskInput) -> str:
    """Return the key a task should use to make its side effects idempotent.

    The key is the same on every attempt of the task, because a task runs at
    least once. For ``keyed`` tasks it is the key the orchestrator resolved
    from the task's template. Otherwise it is ``<run id>:<task id>``, with
    ``:<item index>`` appended for a fan-out item.
    """
    if task.idempotency_mode == "keyed" and task.idempotency_key:
        return task.idempotency_key
    key = f"{task.run_id}:{task.task_id}"
    if task.item_index is not None:
        key += f":{task.item_index}"
    return key


def task_row_id(task_id: str, item_index: int | None) -> str:
    """Name a task attempt as the run index does: ``task[item]`` for fan-out items."""
    return task_id if item_index is None else f"{task_id}[{item_index}]"


def heartbeat_interval(timeout: float | None) -> float | None:
    """Return how often to heartbeat for a heartbeat timeout in seconds.

    None (no heartbeats) when the task has no heartbeat timeout. Otherwise a
    quarter of the timeout, never below ``MIN_HEARTBEAT_INTERVAL`` and always
    below the timeout. The Temporal SDK may hold heartbeats back for up to
    0.8 times the timeout; a quarter leaves room for that.
    """
    if timeout is None or timeout <= 0:
        return None
    return max(timeout / 4, min(MIN_HEARTBEAT_INTERVAL, timeout / 2))


class OutputError(Exception):
    """A task returned outputs the worker cannot send. Never retried."""

    def __init__(self, error_type: str, message: str) -> None:
        super().__init__(message)
        self.error_type = error_type


def encode_outputs(result: object, limit: int = DEFAULT_MAX_OUTPUT_BYTES) -> dict[str, Any]:
    """Check a task's return value and return it as plain JSON data.

    ``None`` means no outputs. Anything else must be a dict with string keys
    whose JSON encoding (UTF-8, without NaN or infinity) is at most ``limit``
    bytes. Raises :class:`OutputError` otherwise.
    """
    if result is None:
        return {}
    if not isinstance(result, Mapping):
        raise OutputError(
            INVALID_OUTPUT,
            f"task returned {type(result).__name__}; return a dict of outputs or None",
        )
    bad = [repr(k) for k in result if not isinstance(k, str)]
    if bad:
        raise OutputError(INVALID_OUTPUT, f"output names must be strings, got {', '.join(bad)}")
    try:
        data = json.dumps(dict(result), allow_nan=False, ensure_ascii=False, separators=(",", ":"))
    except (TypeError, ValueError) as exc:
        raise OutputError(INVALID_OUTPUT, f"task outputs are not JSON-serialisable: {exc}") from exc
    size = len(data.encode("utf-8"))
    if size > limit:
        raise OutputError(
            OUTPUT_TOO_LARGE,
            f"task outputs are {size} bytes, over the limit of {limit} bytes; "
            "store large data elsewhere and return a reference to it",
        )
    decoded: dict[str, Any] = json.loads(data)
    return decoded


def error_message(exc: BaseException) -> str:
    """Return ``<type>: <message>``, cut to ``MAX_ERROR_MESSAGE`` characters."""
    text = str(exc)
    msg = f"{type(exc).__name__}: {text}" if text else type(exc).__name__
    if len(msg) > MAX_ERROR_MESSAGE:
        msg = msg[: MAX_ERROR_MESSAGE - 3] + "..."
    return msg


@dataclass(frozen=True)
class LogIdentity:
    """The task attempt a log line belongs to."""

    run_id: str
    task_id: str
    item_index: int | None
    attempt: int


def _no_heartbeat(*_details: object) -> None:
    return None


@dataclass
class TaskContext:
    """What a running task can read and do. Get it with :func:`current_task`."""

    input: TaskInput
    #: Stable across attempts; use it to make side effects idempotent.
    idempotency_key: str
    #: Set when the run or task is cancelled. Sync tasks should check it.
    cancelled: threading.Event = field(default_factory=threading.Event)
    _heartbeat: Callable[..., None] = _no_heartbeat
    #: Language model calls of this attempt, with their tokens and cost.
    usage: UsageLedger = field(default_factory=UsageLedger)

    @property
    def run_id(self) -> str:
        return self.input.run_id

    @property
    def task_id(self) -> str:
        return self.input.task_id

    @property
    def item_index(self) -> int | None:
        return self.input.item_index

    @property
    def attempt(self) -> int:
        return self.input.attempt

    @property
    def idempotency_mode(self) -> str:
        return self.input.idempotency_mode

    @property
    def log_identity(self) -> LogIdentity:
        return LogIdentity(self.run_id, self.task_id, self.item_index, self.attempt)

    @property
    def logger(self) -> logging.Logger:
        """A logger whose records are stored with this task attempt's logs.

        Records of any other logger used while the task runs are stored too.
        """
        return logging.getLogger("ajs.task")

    def heartbeat(self, *details: object) -> None:
        """Report progress now. The worker also heartbeats on its own."""
        self._heartbeat(*details)


_CURRENT: contextvars.ContextVar[TaskContext | None] = contextvars.ContextVar(
    "ajs_task", default=None
)


def current_task() -> TaskContext:
    """Return the context of the task running in this thread or coroutine.

    Raises ``RuntimeError`` outside a task run by a worker.
    """
    ctx = _CURRENT.get()
    if ctx is None:
        raise RuntimeError("ajs.current_task() is only available while a worker runs a task")
    return ctx


def current_task_or_none() -> TaskContext | None:
    """Return the running task's context, or None."""
    return _CURRENT.get()


def set_current(ctx: TaskContext | None) -> contextvars.Token[TaskContext | None]:
    """Make ``ctx`` the current task; undo with :func:`reset_current`."""
    return _CURRENT.set(ctx)


def reset_current(token: contextvars.Token[TaskContext | None]) -> None:
    _CURRENT.reset(token)
