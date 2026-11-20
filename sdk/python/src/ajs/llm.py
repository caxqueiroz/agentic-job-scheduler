"""Language model calls for ``llm`` tasks.

A deployment picks one provider with environment variables; nothing is sent
anywhere unless it does:

- ``AJS_LLM_PROVIDER``: ``stub`` (the default), ``anthropic`` or ``openai``
  (any OpenAI-compatible chat completions API).
- ``AJS_LLM_BASE_URL``: the API's base URL. Required for ``openai``
  (for example ``https://host/v1``); ``anthropic`` defaults to its public API.
- ``AJS_LLM_API_KEY_ENV``: the *name* of the environment variable holding the
  API key. The key itself is read only when a request is built, and never
  logged.
- ``AJS_LLM_PRICES_FILE``: a JSON price table,
  ``{"<model>": {"input": "3.00", "output": "15.00"}}`` in USD per million
  tokens. Calls of models without a price record tokens but no cost.
- ``AJS_LLM_TIMEOUT``: seconds per call, default 120.

An ``llm`` task either returns its outputs, or returns a :class:`Prompt`: the
worker then calls the provider, validates the answer against the task's
output schema and returns it as the task's outputs. Task code can also call
:func:`complete` itself, any number of times. Every call's tokens and cost are
recorded for the attempt, even when the attempt then fails.

Errors are :class:`~ajs.errors.SafeError` subclasses: their messages never
hold prompts, completions, response bodies or keys.
"""

from __future__ import annotations

import json
import os
import threading
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any, Final, Protocol

from . import _http, runtime
from .errors import AgentConfigError, InvalidModelOutput, ModelRefusal, ProviderError, SafeError
from .schema import check_supported, validate
from .usage import PriceTable

DEFAULT_MAX_TOKENS: Final = 1024
DEFAULT_TIMEOUT: Final = 120.0
ANTHROPIC_URL: Final = "https://api.anthropic.com"
ANTHROPIC_VERSION: Final = "2023-06-01"


@dataclass(frozen=True)
class Message:
    role: str  # "user" or "assistant"
    content: str


@dataclass(frozen=True)
class Prompt:
    """What an ``llm`` task asks the model.

    Give ``user`` for a single question, or ``messages`` for a conversation.
    ``model`` defaults to the task's ``model`` setting.
    """

    user: str | None = None
    system: str | None = None
    messages: Sequence[Message] = ()
    model: str | None = None
    max_tokens: int = DEFAULT_MAX_TOKENS

    def to_messages(self) -> list[Message]:
        out = list(self.messages)
        if self.user is not None:
            out.append(Message("user", self.user))
        return out


@dataclass(frozen=True)
class LLMRequest:
    model: str
    messages: Sequence[Message]
    system: str | None = None
    max_tokens: int = DEFAULT_MAX_TOKENS
    #: When set, the answer must be a JSON value matching it.
    json_schema: Mapping[str, Any] | None = None


@dataclass(frozen=True)
class LLMResponse:
    text: str
    input_tokens: int
    output_tokens: int
    model: str
    stop_reason: str | None = None
    request_id: str | None = None
    refused: bool = False
    #: The parsed JSON answer, for a request with a schema.
    data: Any = None


class Provider(Protocol):
    """A language model API. ``complete`` must not raise once it has an
    answer with token counts: refusals are reported with ``refused``, so the
    tokens are recorded before the caller fails the attempt."""

    @property
    def name(self) -> str: ...

    def complete(self, request: LLMRequest) -> LLMResponse: ...


def _words(text: str) -> int:
    return len(text.split())


def _example(schema: object) -> Any:
    """A deterministic value matching common schemas, for the stub."""
    if not isinstance(schema, Mapping):
        return None
    if "const" in schema:
        return schema["const"]
    if isinstance(schema.get("enum"), list) and schema["enum"]:
        return schema["enum"][0]
    t = schema.get("type")
    t = t[0] if isinstance(t, list) and t else t
    if t == "object" or "properties" in schema:
        props = schema.get("properties")
        if not isinstance(props, Mapping):
            return {}
        return {k: _example(v) for k, v in props.items()}
    if t == "array":
        n = schema.get("minItems", 0) if isinstance(schema.get("minItems"), int) else 0
        return [_example(schema.get("items")) for _ in range(n)]
    if t == "string":
        return "stub" + "x" * max((schema.get("minLength") or 0) - 4, 0)
    if t in ("integer", "number"):
        m = schema.get("minimum")
        return m if isinstance(m, int | float) and not isinstance(m, bool) else 0
    if t == "boolean":
        return True
    if t == "null":
        return None
    return "stub"


@dataclass
class StubProvider:
    """A deterministic provider that never leaves the process: the default,
    and the only provider used in tests.

    Without ``responses`` it answers ``"stub response"``, or a value built
    from the request's schema. With ``responses`` it returns them in order
    (texts, or the string ``"<refuse>"`` for a refusal), repeating the last.
    Token counts are the number of words in and out.
    """

    name: str = "stub"
    responses: Sequence[str] = ()
    calls: list[LLMRequest] = field(default_factory=list)
    _lock: threading.Lock = field(default_factory=threading.Lock, repr=False)

    def complete(self, request: LLMRequest) -> LLMResponse:
        with self._lock:
            n = len(self.calls)
            self.calls.append(request)
        tokens_in = sum(_words(m.content) for m in request.messages) + _words(request.system or "")
        if self.responses:
            text = self.responses[min(n, len(self.responses) - 1)]
        elif request.json_schema is not None:
            text = json.dumps(_example(request.json_schema))
        else:
            text = "stub response"
        refused = text == "<refuse>"
        return LLMResponse(
            text="" if refused else text,
            input_tokens=tokens_in,
            output_tokens=0 if refused else _words(text),
            model=request.model,
            stop_reason="refusal" if refused else "end_turn",
            refused=refused,
        )


def _api_key(env_name: str | None, provider: str) -> str | None:
    if not env_name:
        return None
    key = os.environ.get(env_name)
    if not key:
        raise AgentConfigError(
            provider, "the API key variable named by AJS_LLM_API_KEY_ENV is not set"
        )
    return key


def _provider_error(provider: str) -> _http.ErrorFactory:
    def make(description: str, status: int | None, retryable: bool) -> SafeError:
        return ProviderError(provider, description, status=status, retryable=retryable)

    return make


def _schema_instruction(schema: Mapping[str, Any]) -> str:
    return "Answer with only a JSON value, no prose, matching this JSON Schema: " + json.dumps(
        schema, sort_keys=True
    )


@dataclass(frozen=True)
class AnthropicProvider:
    """The Anthropic Messages API. Structured output is asked for in the
    system prompt and checked by the worker."""

    api_key_env: str | None = None
    base_url: str = ANTHROPIC_URL
    timeout: float = DEFAULT_TIMEOUT
    name: str = "anthropic"

    def complete(self, request: LLMRequest) -> LLMResponse:
        system = request.system or ""
        if request.json_schema is not None:
            system = (system + "\n\n" if system else "") + _schema_instruction(request.json_schema)
        body: dict[str, Any] = {
            "model": request.model,
            "max_tokens": request.max_tokens,
            "messages": [{"role": m.role, "content": m.content} for m in request.messages],
        }
        if system:
            body["system"] = system
        headers = {"anthropic-version": ANTHROPIC_VERSION}
        key = _api_key(self.api_key_env, self.name)
        if key:
            headers["x-api-key"] = key
        resp = _http.post_json(
            self.base_url.rstrip("/") + "/v1/messages",
            body,
            headers=headers,
            timeout=self.timeout,
            source=self.name,
            error=_provider_error(self.name),
            request_id_headers=("request-id",),
        )
        data = _decode(resp, self.name)
        try:
            usage = data.get("usage") or {}
            blocks = data.get("content") or []
            text = "".join(
                b.get("text", "")
                for b in blocks
                if isinstance(b, Mapping) and b.get("type") == "text"
            )
            stop = data.get("stop_reason")
            return LLMResponse(
                text=text,
                input_tokens=int(usage.get("input_tokens") or 0),
                output_tokens=int(usage.get("output_tokens") or 0),
                model=str(data.get("model") or request.model),
                stop_reason=stop if isinstance(stop, str) else None,
                request_id=_http.request_id(resp.headers, "request-id"),
                refused=stop == "refusal",
            )
        except (AttributeError, TypeError, ValueError):
            failure = ProviderError(self.name, "unexpected response format", status=resp.status)
        raise failure


@dataclass(frozen=True)
class OpenAICompatibleProvider:
    """An OpenAI-compatible ``/chat/completions`` API at ``base_url``.
    Structured output uses ``response_format`` with the task's schema."""

    base_url: str
    api_key_env: str | None = None
    timeout: float = DEFAULT_TIMEOUT
    name: str = "openai"

    def complete(self, request: LLMRequest) -> LLMResponse:
        messages: list[dict[str, str]] = []
        if request.system:
            messages.append({"role": "system", "content": request.system})
        messages += [{"role": m.role, "content": m.content} for m in request.messages]
        body: dict[str, Any] = {
            "model": request.model,
            "messages": messages,
            "max_tokens": request.max_tokens,
        }
        if request.json_schema is not None:
            body["response_format"] = {
                "type": "json_schema",
                "json_schema": {"name": "output", "schema": dict(request.json_schema)},
            }
        headers: dict[str, str] = {}
        key = _api_key(self.api_key_env, self.name)
        if key:
            headers["Authorization"] = "Bearer " + key
        resp = _http.post_json(
            self.base_url.rstrip("/") + "/chat/completions",
            body,
            headers=headers,
            timeout=self.timeout,
            source=self.name,
            error=_provider_error(self.name),
            request_id_headers=("x-request-id",),
        )
        data = _decode(resp, self.name)
        try:
            usage = data.get("usage") or {}
            choice = (data.get("choices") or [{}])[0]
            msg = choice.get("message") or {}
            refusal = msg.get("refusal")
            content = msg.get("content")
            finish = choice.get("finish_reason")
            return LLMResponse(
                text=content if isinstance(content, str) else "",
                input_tokens=int(usage.get("prompt_tokens") or 0),
                output_tokens=int(usage.get("completion_tokens") or 0),
                model=str(data.get("model") or request.model),
                stop_reason=finish if isinstance(finish, str) else None,
                request_id=_http.request_id(resp.headers, "x-request-id"),
                refused=bool(refusal) or finish == "content_filter",
            )
        except (AttributeError, TypeError, ValueError, IndexError):
            failure = ProviderError(self.name, "unexpected response format", status=resp.status)
        raise failure


def _decode(resp: _http.Response, provider: str) -> Mapping[str, Any]:
    try:
        data = resp.json()
    except (UnicodeDecodeError, ValueError):
        data = None
    if not isinstance(data, Mapping):
        raise ProviderError(provider, "response is not a JSON object", status=resp.status)
    return data


@dataclass(frozen=True)
class LLMConfig:
    """A deployment's provider and prices."""

    provider: Provider
    prices: PriceTable = field(default_factory=PriceTable)

    @classmethod
    def from_env(cls, env: Mapping[str, str] | None = None) -> LLMConfig:
        env = os.environ if env is None else env
        kind = (env.get("AJS_LLM_PROVIDER") or "stub").strip().lower()
        base = env.get("AJS_LLM_BASE_URL") or ""
        key_env = env.get("AJS_LLM_API_KEY_ENV") or None
        try:
            timeout = float(env.get("AJS_LLM_TIMEOUT") or DEFAULT_TIMEOUT)
        except ValueError:
            raise AgentConfigError("llm", "AJS_LLM_TIMEOUT must be a number of seconds") from None
        if timeout <= 0:
            raise AgentConfigError("llm", "AJS_LLM_TIMEOUT must be positive")
        provider: Provider
        if kind == "stub":
            provider = StubProvider()
        elif kind == "anthropic":
            if not key_env:
                raise AgentConfigError("anthropic", "AJS_LLM_API_KEY_ENV is required")
            provider = AnthropicProvider(
                api_key_env=key_env, base_url=base or ANTHROPIC_URL, timeout=timeout
            )
        elif kind == "openai":
            if not base:
                raise AgentConfigError("openai", "AJS_LLM_BASE_URL is required")
            provider = OpenAICompatibleProvider(base_url=base, api_key_env=key_env, timeout=timeout)
        else:
            raise AgentConfigError("llm", "AJS_LLM_PROVIDER must be stub, anthropic or openai")
        prices_file = env.get("AJS_LLM_PRICES_FILE")
        prices = PriceTable.from_file(prices_file) if prices_file else PriceTable()
        return cls(provider, prices)


_config_lock = threading.Lock()
_config: LLMConfig | None = None


def configure(config: LLMConfig | None) -> None:
    """Set the provider and prices used by :func:`complete` (None: read the
    environment again on next use)."""
    global _config
    with _config_lock:
        _config = config


def current_config() -> LLMConfig:
    global _config
    with _config_lock:
        cfg = _config
        if cfg is None:
            cfg = LLMConfig.from_env()
            _config = cfg
        return cfg


def complete(
    prompt: Prompt | str,
    *,
    schema: Mapping[str, Any] | None = None,
    model: str | None = None,
) -> LLMResponse:
    """Call the deployment's model from inside a running task.

    The call's tokens and cost are recorded for the task attempt before the
    answer is checked. With ``schema`` the answer must be JSON matching it;
    otherwise :class:`~ajs.errors.InvalidModelOutput` is raised. A refusal
    raises :class:`~ajs.errors.ModelRefusal`.
    """
    ctx = runtime.current_task()
    if isinstance(prompt, str):
        prompt = Prompt(user=prompt)
    cfg = current_config()
    name = model or prompt.model or ctx.input.config.get("model")
    if not isinstance(name, str) or not name:
        raise AgentConfigError("llm", "no model: set model= on the task or the prompt")
    if schema is not None:
        # Before the call: a schema we cannot enforce must not cost tokens.
        check_supported(schema, "llm output schema")
    request = LLMRequest(
        model=name,
        messages=prompt.to_messages(),
        system=prompt.system,
        max_tokens=prompt.max_tokens,
        json_schema=schema,
    )
    provider = cfg.provider.name
    resp = cfg.provider.complete(request)
    # Recorded before the answer is checked: the provider has billed it.
    ctx.usage.record(provider, name, resp.input_tokens, resp.output_tokens, cfg.prices.get(name))
    if resp.refused:
        raise ModelRefusal(provider, "the model refused to answer", request_id=resp.request_id)
    if schema is None:
        return resp
    data, problems = _parse(resp.text, schema)
    if problems:
        raise InvalidModelOutput(
            provider,
            "model output does not match the schema: " + ", ".join(problems),
            request_id=resp.request_id,
        )
    return LLMResponse(
        text=resp.text,
        input_tokens=resp.input_tokens,
        output_tokens=resp.output_tokens,
        model=resp.model,
        stop_reason=resp.stop_reason,
        request_id=resp.request_id,
        data=data,
    )


def _parse(text: str, schema: Mapping[str, Any]) -> tuple[Any, list[str]]:
    body = text.strip()
    if body.startswith("```"):  # a fenced JSON block
        body = body.strip("`")
        if body.startswith("json"):
            body = body[4:]
    try:
        data = json.loads(body)
    except ValueError:
        return None, ["/: not JSON"]
    return data, validate(data, schema)
