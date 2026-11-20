"""The failure summary activity, with the stub provider only."""

from __future__ import annotations

import json
from typing import Any

import pytest
from temporalio.exceptions import ApplicationError
from temporalio.testing import ActivityEnvironment

from ajs import explainer
from ajs.errors import AgentConfigError
from ajs.llm import LLMConfig, StubProvider

# A redacted explanation as the API sends it (proto field names).
EXPLANATION: dict[str, Any] = {
    "run_id": "00000000-0000-4000-8000-000000000002",
    "job_name": "digest",
    "status": "RUN_STATUS_FAILED",
    "summary": "Task fetch failed after 2 attempt(s), classified as rate limit: quota (HTTP 429).",
    "classification": "FAILURE_CLASS_RATE_LIMIT",
    "suggested_steps": ["Wait for the rate limit window to pass."],
    "run_error": "task fetch failed: quota (HTTP 429)",
    "path": ["list", "fetch"],
    "failed_task": {
        "task_row_id": "fetch",
        "task_id": "fetch",
        "attempts": 2,
        "error": "quota (HTTP 429) token=[redacted]",
        "error_type": "RateLimited",
        "last_logs": [{"seq": "0", "message": "calling the provider"}],
        "inputs": {"query": "synthetic-input-value", "api_key": "[redacted]"},
    },
    "run_inputs": {"topic": "synthetic-run-input"},
}


def test_prompt_holds_the_facts_but_no_inputs() -> None:
    prompt = explainer.build_prompt(EXPLANATION)
    for fact in ("digest", "rate limit", "list -> fetch", "RateLimited", "calling the provider"):
        assert fact in prompt
    assert "synthetic-input-value" not in prompt
    assert "synthetic-run-input" not in prompt


def test_summarize_uses_the_provider() -> None:
    stub = StubProvider(responses=["The provider rate limited fetch; retry later."])
    got = explainer.summarize(EXPLANATION, LLMConfig(stub), "stub")
    assert got.text == "The provider rate limited fetch; retry later."
    assert got.provider == "stub" and got.model == "stub" and not got.refused
    assert got.input_tokens > 0 and got.output_tokens == 7
    (req,) = stub.calls
    assert req.system == explainer.SYSTEM
    assert req.max_tokens == explainer.MAX_TOKENS
    assert req.messages[0].content == explainer.build_prompt(EXPLANATION)


def test_refusal_returns_no_text() -> None:
    got = explainer.summarize(EXPLANATION, LLMConfig(StubProvider(responses=["<refuse>"])), "stub")
    assert got.refused and got.text == ""


def test_activity_round_trip() -> None:
    act = explainer.make_activity(LLMConfig(StubProvider()), "stub")
    out = ActivityEnvironment().run(act, {"explanation": json.dumps(EXPLANATION)})
    assert out["text"] == "stub response"
    assert out["provider"] == "stub"


@pytest.mark.parametrize("payload", [{}, {"explanation": "not json"}, {"explanation": "[1]"}])
def test_activity_rejects_bad_payloads(payload: dict[str, Any]) -> None:
    act = explainer.make_activity(LLMConfig(StubProvider()), "stub")
    with pytest.raises(ApplicationError) as err:
        ActivityEnvironment().run(act, payload)
    assert err.value.non_retryable


def test_model_from_env() -> None:
    stub = LLMConfig(StubProvider())
    assert explainer.model_from_env(stub, {}) == "stub"
    assert explainer.model_from_env(stub, {"AJS_EXPLAIN_MODEL": "m1"}) == "m1"

    class Real:
        name = "anthropic"

    with pytest.raises(AgentConfigError):
        explainer.model_from_env(LLMConfig(Real()), {})  # type: ignore[arg-type]
