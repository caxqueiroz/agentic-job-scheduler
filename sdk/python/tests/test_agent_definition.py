"""SDK surface of agent tasks: approval timeouts and the output schema."""

from __future__ import annotations

import pytest

import ajs
from ajs import runtime


def test_approval_on_timeout_is_stored_only_when_given() -> None:
    assert ajs.approval("a", message="ok?").config == {"message": "ok?"}
    t = ajs.approval("b", message="ok?", on_timeout="approve")
    assert t.config == {"message": "ok?", "on_timeout": "approve"}
    with pytest.raises(ajs.SpecError, match="on_timeout"):
        ajs.approval("c", message="ok?", on_timeout="maybe")  # type: ignore[arg-type]


def _payload(**over: object) -> dict[str, object]:
    base: dict[str, object] = {
        "namespace_id": "ns",
        "run_id": "r",
        "task_id": "t",
        "function": "m:f",
        "kind": "llm",
    }
    base.update(over)
    return base


def test_task_input_reads_the_output_schema() -> None:
    schema = {"type": "object", "required": ["a"]}
    assert runtime.TaskInput.from_payload(_payload(output_schema=schema)).output_schema == schema
    assert runtime.TaskInput.from_payload(_payload()).output_schema is None
    with pytest.raises(ValueError, match="output_schema"):
        runtime.TaskInput.from_payload(_payload(output_schema="nope"))


def test_prompt_messages() -> None:
    history = [ajs.Message("user", "first"), ajs.Message("assistant", "reply")]
    p = ajs.Prompt(user="last", messages=history)
    assert [m.content for m in p.to_messages()] == ["first", "reply", "last"]
