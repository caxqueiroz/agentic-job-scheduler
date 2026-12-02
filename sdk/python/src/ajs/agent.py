"""How the worker runs ``llm`` and ``tool`` tasks and reports their usage.

This module does not depend on Temporal; ``ajs.worker`` wires it in:

- :func:`finish` turns a task function's return value into outputs: a
  :class:`~ajs.llm.Prompt` from an ``llm`` task is sent to the provider, and
  the arguments returned by a ``tool`` task are sent to its tool.
- :func:`result` wraps the outputs of an ``llm`` task in the versioned
  envelope the orchestrator reads, ``{"$ajs": 1, "outputs": ..., "usage": ...}``.
  Other kinds keep returning plain outputs.
- :func:`failure` describes an exception as the worker raises it: a
  :class:`~ajs.errors.SafeError` keeps its safe message and type, and any
  usage the attempt incurred rides in the error details, so tokens billed
  before a failure still count.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any, Final

from . import clienttls, llm, runtime, serviceauth, tools
from .errors import AgentConfigError, InvalidToolArguments, SafeError

ENVELOPE_KEY: Final = "$ajs"
ENVELOPE_VERSION: Final = 1
USAGE_DETAILS_KEY: Final = "$ajs_usage"


def finish(value: object, task: runtime.TaskInput, ctx: runtime.TaskContext) -> object:
    """Return the outputs of a task whose function returned ``value``.

    Blocking (it may call a provider or a tool): run it in a thread.
    """
    if task.kind == "llm" and isinstance(value, llm.Prompt):
        schema = task.output_schema
        resp = llm.complete(value, schema=schema)
        if schema is None:
            return {"text": resp.text}
        if not isinstance(resp.data, Mapping):
            return {"result": resp.data}
        return dict(resp.data)
    if task.kind == "tool":
        name = task.config.get("tool")
        if not isinstance(name, str) or not name:
            raise AgentConfigError(task.task_id, "a tool task needs tool= in its definition")
        tool = tools.current_tools().get(name)
        tls = clienttls.from_config(task.config, task.task_id)
        assertion = serviceauth.from_config(task.config, task.task_id)
        if value is None:
            value = {}
        if not isinstance(value, Mapping):
            raise InvalidToolArguments(name, "a tool task must return its arguments as a dict")
        return tools.call(tool, value, ctx.idempotency_key, tls=tls, assertion=assertion)
    return value


def result(
    outputs: dict[str, Any], task: runtime.TaskInput, ctx: runtime.TaskContext
) -> dict[str, Any]:
    """Wrap an ``llm`` task's outputs with its usage; other kinds unchanged."""
    if task.kind != "llm":
        return outputs
    return {ENVELOPE_KEY: ENVELOPE_VERSION, "outputs": outputs, "usage": ctx.usage.to_dict()}


@dataclass(frozen=True)
class Failure:
    """How the worker reports a failed attempt."""

    message: str
    error_type: str
    non_retryable: bool
    #: Temporal error details: at most one JSON object.
    details: tuple[dict[str, Any], ...]
    #: True for SafeErrors: log the message only, without a traceback.
    safe: bool


def failure(exc: BaseException, ctx: runtime.TaskContext | None) -> Failure:
    detail: dict[str, Any] = {}
    usage = ctx.usage.to_dict() if ctx is not None else None
    if usage is not None:
        detail[USAGE_DETAILS_KEY] = usage
    if isinstance(exc, SafeError):
        if exc.retry_after is not None:
            detail["retry_after_s"] = exc.retry_after
        return Failure(
            message=str(exc)[: runtime.MAX_ERROR_MESSAGE],
            error_type=exc.error_type,
            non_retryable=not exc.retryable,
            details=(detail,) if detail else (),
            safe=True,
        )
    return Failure(
        message=runtime.error_message(exc),
        error_type=type(exc).__name__,
        non_retryable=False,
        details=(detail,) if detail else (),
        safe=False,
    )


def with_usage(details: Sequence[Any], ctx: runtime.TaskContext) -> tuple[Any, ...] | None:
    """Details of a task's own ``ApplicationError`` with the attempt's usage
    appended as one more detail, or None when there is no usage to add.

    The task's details keep their order and values; the orchestrator looks
    for usage in every detail.
    """
    usage = ctx.usage.to_dict()
    if usage is None:
        return None
    return (*details, {USAGE_DETAILS_KEY: usage})


def heartbeat_details(ctx: runtime.TaskContext) -> tuple[dict[str, Any], ...]:
    """Details for an automatic heartbeat: the usage so far, if any, so a
    timed-out attempt still reports what it billed."""
    usage = ctx.usage.to_dict()
    return ({USAGE_DETAILS_KEY: usage},) if usage is not None else ()
