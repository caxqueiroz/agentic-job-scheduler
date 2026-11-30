"""LLM tasks: the stub provider, the Anthropic and OpenAI-compatible adapters
against a local fake server, structured output, usage and safe errors.

No test calls a real model: the adapters only ever talk to 127.0.0.1.
"""

from __future__ import annotations

import os

import pytest
from agentkit import (
    BODY_MARKER,
    PROMPT_MARKER,
    SECRET_MARKER,
    assert_clean,
    assert_safe_exception,
    captured_logs,
    running,
    task_input,
)
from fakehttp import FakeServer, RawServer, Reply

from ajs import agent, llm
from ajs.errors import (
    AgentConfigError,
    InvalidModelOutput,
    ModelRefusal,
    ProviderError,
    RateLimited,
)
from ajs.usage import Price, PriceTable

KEY_ENV = "AJS_TEST_SYNTH_LLM_KEY"
SCHEMA = {"type": "object", "properties": {"summary": {"type": "string"}}, "required": ["summary"]}
PRICES = PriceTable({"stub-model": Price(37_500, 150_000)})
TEXT = {"Content-Type": "text/plain"}
HTML = {"Content-Type": "text/html"}
EVIL_ID = {"request-id": f"evil {BODY_MARKER}"}


def setup_function() -> None:
    os.environ[KEY_ENV] = SECRET_MARKER


def teardown_function() -> None:
    os.environ.pop(KEY_ENV, None)
    llm.configure(None)


def test_stub_is_the_default_and_stays_local() -> None:
    cfg = llm.LLMConfig.from_env({})
    assert isinstance(cfg.provider, llm.StubProvider)
    assert cfg.prices.get("stub-model") is None


def test_config_from_env() -> None:
    anthropic = {"AJS_LLM_PROVIDER": "anthropic", "AJS_LLM_API_KEY_ENV": KEY_ENV}
    a = llm.LLMConfig.from_env(anthropic).provider
    assert isinstance(a, llm.AnthropicProvider) and a.base_url == llm.ANTHROPIC_URL
    openai = {"AJS_LLM_PROVIDER": "openai", "AJS_LLM_BASE_URL": "http://127.0.0.1:1/v1"}
    o = llm.LLMConfig.from_env(openai).provider
    assert isinstance(o, llm.OpenAICompatibleProvider)
    # The key is never stored or printed: only the variable's name is.
    assert SECRET_MARKER not in repr(a) and KEY_ENV in repr(a)
    for bad in (
        {"AJS_LLM_PROVIDER": "anthropic"},
        {"AJS_LLM_PROVIDER": "openai"},
        {"AJS_LLM_PROVIDER": "other"},
        {"AJS_LLM_TIMEOUT": "soon"},
        {"AJS_LLM_TIMEOUT": "-1"},
    ):
        with pytest.raises(AgentConfigError):
            llm.LLMConfig.from_env(bad)


def test_llm_task_with_the_stub_provider() -> None:
    stub = llm.StubProvider()
    llm.configure(llm.LLMConfig(stub, PRICES))
    task = task_input("llm", output_schema=SCHEMA)
    with running(task) as ctx:
        outputs = agent.finish(llm.Prompt(user="Summarise the synthetic ticket"), task, ctx)
        res = agent.result(outputs, task, ctx)  # type: ignore[arg-type]
    assert outputs == {"summary": "stub"}
    assert res["$ajs"] == 1 and res["outputs"] == {"summary": "stub"}
    usage = res["usage"]
    assert usage["input_tokens"] == 4 and usage["output_tokens"] == 2
    assert usage["cost_pusd"] == 4 * 37_500 + 2 * 150_000 and usage["cost_complete"] is True
    assert stub.calls[0].model == "stub-model" and stub.calls[0].json_schema == SCHEMA


def test_llm_task_without_schema_returns_text() -> None:
    llm.configure(llm.LLMConfig(llm.StubProvider(), PRICES))
    task = task_input("llm")
    with running(task) as ctx:
        assert agent.finish(llm.Prompt(user="hi"), task, ctx) == {"text": "stub response"}


def test_plain_outputs_still_work_and_python_tasks_have_no_envelope() -> None:
    task = task_input("llm")
    with running(task) as ctx:
        assert agent.finish({"draft": "x"}, task, ctx) == {"draft": "x"}
        wrapped = agent.result({"draft": "x"}, task, ctx)
    assert wrapped == {"$ajs": 1, "outputs": {"draft": "x"}, "usage": None}
    py = task_input("python")
    with running(py) as ctx:
        assert agent.result({"a": 1}, py, ctx) == {"a": 1}


def test_invalid_output_keeps_the_usage_and_leaks_nothing() -> None:
    stub = llm.StubProvider(responses=[f'{{"summary": 1, "note": "{PROMPT_MARKER}"}}', "not json"])
    llm.configure(llm.LLMConfig(stub, PRICES))
    task = task_input("llm", output_schema=SCHEMA)
    with captured_logs() as logs, running(task) as ctx:
        with pytest.raises(InvalidModelOutput) as e1:
            agent.finish(llm.Prompt(user=PROMPT_MARKER), task, ctx)
        with pytest.raises(InvalidModelOutput) as e2:
            agent.finish(llm.Prompt(user=PROMPT_MARKER), task, ctx)
        f = agent.failure(e1.value, ctx)
    assert "/summary: type" in str(e1.value) and "not JSON" in str(e2.value)
    assert f.error_type == "InvalidModelOutput" and not f.non_retryable and f.safe
    # Both billed calls are in the failure's details.
    usage = f.details[0][agent.USAGE_DETAILS_KEY]
    assert len(usage["calls"]) == 2 and usage["cost_complete"]
    assert_safe_exception(e1.value)
    assert_clean(f.message, f.details, logs.getvalue())


def test_model_output_keys_stay_out_of_errors_and_logs() -> None:
    schema = {"type": "object", "additionalProperties": {"type": "string"}}
    stub = llm.StubProvider(responses=[f'{{"{SECRET_MARKER}": 1}}'])
    llm.configure(llm.LLMConfig(stub, PRICES))
    task = task_input("llm", output_schema=schema)
    with captured_logs() as logs, running(task) as ctx:
        with pytest.raises(InvalidModelOutput) as e:
            agent.finish(llm.Prompt(user="x"), task, ctx)
        f = agent.failure(e.value, ctx)
    assert "/*: type" in str(e.value)
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


def test_refusal() -> None:
    llm.configure(llm.LLMConfig(llm.StubProvider(responses=["<refuse>"]), PRICES))
    task = task_input("llm", output_schema=SCHEMA)
    with running(task) as ctx:
        with pytest.raises(ModelRefusal) as e:
            agent.finish(llm.Prompt(user="x"), task, ctx)
        f = agent.failure(e.value, ctx)
    assert f.non_retryable and f.error_type == "ModelRefusal"
    assert f.details[0][agent.USAGE_DETAILS_KEY]["input_tokens"] == 1


def test_complete_from_task_code_accumulates_calls() -> None:
    llm.configure(llm.LLMConfig(llm.StubProvider(), PRICES))
    with running(task_input("llm")) as ctx:
        llm.complete("one two")
        llm.complete(llm.Prompt(user="three", model="unpriced-model"))
        usage = ctx.usage.to_dict()
    assert usage is not None and len(usage["calls"]) == 2 and usage["cost_complete"] is False


def test_unsupported_output_schema_fails_before_any_call() -> None:
    stub = llm.StubProvider()
    llm.configure(llm.LLMConfig(stub, PRICES))
    task = task_input("llm", output_schema={"$ref": "#/$defs/out"})
    with running(task) as ctx:
        with pytest.raises(AgentConfigError, match=r"\$ref") as e:
            agent.finish(llm.Prompt(user="x"), task, ctx)
        assert ctx.usage.to_dict() is None
    assert stub.calls == [] and not e.value.retryable


def test_usage_is_added_to_a_task_raised_error() -> None:
    llm.configure(llm.LLMConfig(llm.StubProvider(), PRICES))
    with running(task_input("llm")) as ctx:
        assert agent.with_usage(("own detail",), ctx) is None  # nothing billed yet
        llm.complete("one call")
        details = agent.with_usage(("own detail", {"k": 1}), ctx)
    assert details is not None and details[:2] == ("own detail", {"k": 1})
    assert details[2][agent.USAGE_DETAILS_KEY]["input_tokens"] == 2


def test_no_model_is_a_config_error() -> None:
    llm.configure(llm.LLMConfig(llm.StubProvider()))
    with running(task_input("llm", config={})), pytest.raises(AgentConfigError):
        llm.complete("x")


def test_anthropic_adapter() -> None:
    body = {
        "model": "stub-model",
        "stop_reason": "end_turn",
        "content": [{"type": "text", "text": '{"summary": "ok"}'}],
        "usage": {"input_tokens": 12, "output_tokens": 3},
    }
    reply = Reply(body=body, headers={"request-id": "req_123"})
    with FakeServer(reply) as srv:
        provider = llm.AnthropicProvider(api_key_env=KEY_ENV, base_url=srv.url, timeout=5)
        llm.configure(llm.LLMConfig(provider, PRICES))
        task = task_input("llm", output_schema=SCHEMA)
        with captured_logs() as logs, running(task) as ctx:
            out = agent.finish(llm.Prompt(user=PROMPT_MARKER, system="be brief"), task, ctx)
            usage = ctx.usage.to_dict()
    seen = srv.seen[0]
    assert out == {"summary": "ok"}
    assert seen.path == "/v1/messages" and seen.headers["x-api-key"] == SECRET_MARKER
    assert seen.headers["anthropic-version"] == llm.ANTHROPIC_VERSION
    assert seen.body["messages"] == [{"role": "user", "content": PROMPT_MARKER}]
    assert "JSON Schema" in seen.body["system"]
    assert usage is not None and usage["provider"] == "anthropic" and usage["input_tokens"] == 12
    assert_clean(logs.getvalue())


def test_openai_compatible_adapter() -> None:
    body = {
        "model": "stub-model",
        "choices": [{"finish_reason": "stop", "message": {"content": '{"summary": "ok"}'}}],
        "usage": {"prompt_tokens": 7, "completion_tokens": 2},
    }
    reply = Reply(body=body)
    with FakeServer(reply) as srv:
        provider = llm.OpenAICompatibleProvider(
            base_url=srv.url + "/v1", api_key_env=KEY_ENV, timeout=5
        )
        req = llm.LLMRequest(
            model="stub-model",
            messages=[llm.Message("user", "hi")],
            system="sys",
            json_schema=SCHEMA,
        )
        resp = provider.complete(req)
    seen = srv.seen[0]
    assert seen.path == "/v1/chat/completions"
    assert seen.headers["authorization"] == "Bearer " + SECRET_MARKER
    assert seen.body["messages"][0] == {"role": "system", "content": "sys"}
    assert seen.body["response_format"]["json_schema"]["schema"] == SCHEMA
    assert resp.input_tokens == 7 and resp.output_tokens == 2 and resp.text == '{"summary": "ok"}'


def test_openai_refusal() -> None:
    reply = Reply(body={"choices": [{"message": {"refusal": "no"}}], "usage": {"prompt_tokens": 1}})
    with FakeServer(reply) as srv:
        llm.configure(llm.LLMConfig(llm.OpenAICompatibleProvider(base_url=srv.url, timeout=5)))
        with running(task_input("llm")) as ctx, pytest.raises(ModelRefusal):
            llm.complete("x")
        assert ctx.usage.to_dict() is not None


@pytest.mark.parametrize(
    ("reply", "error", "retryable"),
    [
        (Reply(429, {"error": BODY_MARKER}, {"Retry-After": "12"}), RateLimited, True),
        (Reply(500, {"error": BODY_MARKER, "echo": PROMPT_MARKER}), ProviderError, True),
        (Reply(400, f"bad: {PROMPT_MARKER} {SECRET_MARKER}", TEXT), ProviderError, False),
        (Reply(200, f"<html>{BODY_MARKER}</html>", HTML), ProviderError, True),
        (Reply(200, {"content": BODY_MARKER, "usage": "lots"}), ProviderError, True),
        (Reply(503, {"error": BODY_MARKER}, EVIL_ID), ProviderError, True),
    ],
)
def test_provider_errors_are_classified_and_safe(
    reply: Reply, error: type[Exception], retryable: bool
) -> None:
    with FakeServer(reply) as srv:
        provider = llm.AnthropicProvider(api_key_env=KEY_ENV, base_url=srv.url, timeout=5)
        llm.configure(llm.LLMConfig(provider, PRICES))
        task = task_input("llm", output_schema=SCHEMA)
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(error) as e:
                agent.finish(llm.Prompt(user=PROMPT_MARKER), task, ctx)
            f = agent.failure(e.value, ctx)
    assert f.non_retryable is (not retryable)
    if error is RateLimited:
        assert f.error_type == "RateLimited" and f.details[0]["retry_after_s"] == 12
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


@pytest.mark.parametrize("status", [301, 302, 303, 307, 308])
def test_provider_redirect_is_refused(status: int) -> None:
    # The API key header must never follow a redirect to another origin.
    with FakeServer(Reply(body={})) as elsewhere:
        moved = Reply(status, None, {"Location": elsewhere.url + "/v1/messages"})
        with FakeServer(moved) as srv:
            provider = llm.AnthropicProvider(api_key_env=KEY_ENV, base_url=srv.url, timeout=5)
            llm.configure(llm.LLMConfig(provider, PRICES))
            task = task_input("llm", output_schema=SCHEMA)
            with captured_logs() as logs, running(task) as ctx:
                with pytest.raises(ProviderError, match="redirect refused") as e:
                    agent.finish(llm.Prompt(user=PROMPT_MARKER), task, ctx)
                f = agent.failure(e.value, ctx)
    assert elsewhere.seen == []
    assert len(srv.seen) == 1
    assert f.non_retryable
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


PROTOCOL_ERRORS = [
    # A status line http.client rejects; BadStatusLine keeps the raw line.
    f"HTTP/1.1 SYNTH {SECRET_MARKER}\r\n\r\n".encode(),
    f"{BODY_MARKER} {SECRET_MARKER}\r\n\r\n".encode(),
    # A body shorter than its Content-Length: IncompleteRead keeps the part read.
    (
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n"
        f'{{"text": "{SECRET_MARKER}"'
    ).encode(),
]


@pytest.mark.parametrize("raw", PROTOCOL_ERRORS)
def test_http_protocol_errors_are_safe(raw: bytes) -> None:
    with RawServer(raw) as srv:
        provider = llm.AnthropicProvider(api_key_env=KEY_ENV, base_url=srv.url, timeout=5)
        llm.configure(llm.LLMConfig(provider, PRICES))
        task = task_input("llm", output_schema=SCHEMA)
        with captured_logs() as logs, running(task) as ctx:
            with pytest.raises(ProviderError) as e:
                agent.finish(llm.Prompt(user=PROMPT_MARKER), task, ctx)
            f = agent.failure(e.value, ctx)
    assert e.value.retryable and f.safe
    assert_safe_exception(e.value)
    assert_clean(f.message, f.details, logs.getvalue())


def test_provider_timeout_and_connection_errors() -> None:
    with FakeServer(Reply(body={}, delay=1.0)) as srv:
        provider = llm.OpenAICompatibleProvider(base_url=srv.url, timeout=0.2)
        with pytest.raises(ProviderError) as e:
            req = llm.LLMRequest(model="m", messages=[llm.Message("user", PROMPT_MARKER)])
            provider.complete(req)
    assert "timed out" in str(e.value) and e.value.retryable
    assert_safe_exception(e.value)
    closed = llm.OpenAICompatibleProvider(base_url="http://127.0.0.1:9", timeout=1)
    with pytest.raises(ProviderError) as e2:
        closed.complete(llm.LLMRequest(model="m", messages=[]))
    assert e2.value.retryable


def test_missing_api_key_variable() -> None:
    os.environ.pop(KEY_ENV, None)
    provider = llm.AnthropicProvider(api_key_env=KEY_ENV, base_url="http://127.0.0.1:9")
    with pytest.raises(AgentConfigError):
        provider.complete(llm.LLMRequest(model="m", messages=[]))
