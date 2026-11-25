"""Language model summaries of failure explanations.

The API's ``RunService.ExplainFailure`` can add a short summary written by a
language model. It is off by default (``AJS_EXPLAIN_LLM_SUMMARY`` on the API).
When it is on, the API starts the ``ajs.SummarizeFailure`` workflow, which
runs the ``ajs.SummarizeFailure`` activity served by this module:

    python -m ajs.explainer

The model is the deployment's AJS-07 provider (:class:`ajs.llm.LLMConfig`,
``AJS_LLM_PROVIDER``, default ``stub``), so nothing leaves the process unless
a real provider is configured. Settings:

- ``TEMPORAL_ADDRESS``, ``TEMPORAL_NAMESPACE``: as for the task worker.
- ``AJS_EXPLAIN_TASK_QUEUE``: the queue to poll, default ``ajs-explain``.
- ``AJS_EXPLAIN_MODEL``: the model to ask; required unless the provider is
  ``stub``.

The explanation it receives is already redacted by the API. The prompt holds
only the summary, classification, errors, path, suggested steps and log
lines, never inputs, and is never logged.
"""

from __future__ import annotations

import asyncio
import json
import logging
import os
import signal
import sys
from collections.abc import Mapping
from concurrent.futures import ThreadPoolExecutor
from dataclasses import asdict, dataclass
from typing import Any, Final

from temporalio import activity
from temporalio.client import Client as TemporalClient
from temporalio.exceptions import ApplicationError
from temporalio.worker import Worker

from ajs import telemetry
from ajs.errors import AgentConfigError, SafeError
from ajs.llm import LLMConfig, LLMRequest, Message, StubProvider

ACTIVITY: Final = "ajs.SummarizeFailure"
DEFAULT_TASK_QUEUE: Final = "ajs-explain"
MAX_TOKENS: Final = 400
MAX_LOG_LINES: Final = 20
MAX_FIELD_CHARS: Final = 2000

SYSTEM: Final = (
    "You explain why a job run failed to the engineer who owns it. "
    "Answer in at most four plain sentences: what failed, the likely cause, "
    "and the most useful next step. Use only the facts given. Never guess "
    "at secret values; text shown as [redacted] was removed on purpose."
)


@dataclass(frozen=True)
class SummaryResult:
    """What the activity returns (``SummarizeResult`` on the Go side)."""

    text: str
    provider: str
    model: str
    input_tokens: int
    output_tokens: int
    refused: bool = False


def _clip(value: object) -> str:
    text = "" if value is None else str(value)
    return text if len(text) <= MAX_FIELD_CHARS else text[:MAX_FIELD_CHARS] + "…"


def _class_name(value: object) -> str:
    return str(value or "").removeprefix("FAILURE_CLASS_").lower().replace("_", " ")


def build_prompt(explanation: Mapping[str, Any]) -> str:
    """The user message for a redacted explanation (proto field names)."""
    lines = [
        f"Job: {_clip(explanation.get('job_name'))}",
        f"Summary: {_clip(explanation.get('summary'))}",
        f"Classification: {_class_name(explanation.get('classification'))}",
    ]
    if explanation.get("run_error"):
        lines.append(f"Run error: {_clip(explanation['run_error'])}")
    path = explanation.get("path") or []
    if path:
        lines.append("Path: " + " -> ".join(_clip(p) for p in path))
    ft = explanation.get("failed_task")
    if isinstance(ft, Mapping):
        lines.append(
            f"Failed task: {_clip(ft.get('task_row_id'))} after {ft.get('attempts', 0)} attempt(s)"
        )
        if ft.get("error_type"):
            lines.append(f"Error type: {_clip(ft['error_type'])}")
        if ft.get("error"):
            lines.append(f"Error: {_clip(ft['error'])}")
        logs = [entry for entry in ft.get("last_logs") or [] if isinstance(entry, Mapping)]
        if logs:
            lines.append("Last log lines:")
            lines.extend("  " + _clip(entry.get("message")) for entry in logs[-MAX_LOG_LINES:])
    steps = explanation.get("suggested_steps") or []
    if steps:
        lines.append("Suggested steps:")
        lines.extend("  - " + _clip(s) for s in steps)
    return "\n".join(lines)


def summarize(explanation: Mapping[str, Any], config: LLMConfig, model: str) -> SummaryResult:
    """Ask the configured provider for a summary of one explanation."""
    provider = config.provider
    resp = provider.complete(
        LLMRequest(
            model=model,
            system=SYSTEM,
            messages=[Message("user", build_prompt(explanation))],
            max_tokens=MAX_TOKENS,
        )
    )
    return SummaryResult(
        text="" if resp.refused else resp.text.strip(),
        provider=provider.name,
        model=resp.model or model,
        input_tokens=resp.input_tokens,
        output_tokens=resp.output_tokens,
        refused=resp.refused,
    )


def model_from_env(config: LLMConfig, env: Mapping[str, str] | None = None) -> str:
    e = os.environ if env is None else env
    model = (e.get("AJS_EXPLAIN_MODEL") or "").strip()
    if model:
        return model
    if isinstance(config.provider, StubProvider):
        return "stub"
    raise AgentConfigError("explainer", "AJS_EXPLAIN_MODEL is required with a real provider")


def make_activity(config: LLMConfig, model: str) -> Any:
    """The ``ajs.SummarizeFailure`` activity. Its payload is
    ``{"explanation": "<FailureExplanation as JSON>"}``."""

    @activity.defn(name=ACTIVITY)
    def summarize_failure(payload: dict[str, Any]) -> dict[str, Any]:
        try:
            explanation = json.loads(payload["explanation"])
        except (KeyError, TypeError, ValueError):
            raise ApplicationError(
                "the explanation is not JSON", type="InvalidInput", non_retryable=True
            ) from None
        if not isinstance(explanation, Mapping):
            raise ApplicationError(
                "the explanation is not an object", type="InvalidInput", non_retryable=True
            )
        try:
            return asdict(summarize(explanation, config, model))
        except SafeError as exc:
            # Safe message only: no prompt, completion or response body.
            raise ApplicationError(
                str(exc), type=exc.error_type, non_retryable=not exc.retryable
            ) from None

    return summarize_failure


async def serve(stop: asyncio.Event, logger: logging.Logger) -> int:
    config = LLMConfig.from_env()
    model = model_from_env(config)
    queue = os.environ.get("AJS_EXPLAIN_TASK_QUEUE") or DEFAULT_TASK_QUEUE
    tracing = telemetry.setup_tracing("ajs-explainer")
    try:
        return await _serve(config, model, queue, tracing, stop, logger)
    finally:
        if tracing is not None:
            await asyncio.to_thread(tracing.shutdown)


async def _serve(
    config: LLMConfig,
    model: str,
    queue: str,
    tracing: telemetry.Tracing | None,
    stop: asyncio.Event,
    logger: logging.Logger,
) -> int:
    client = await TemporalClient.connect(
        os.environ.get("TEMPORAL_ADDRESS") or "localhost:7233",
        namespace=os.environ.get("TEMPORAL_NAMESPACE") or "default",
        interceptors=tracing.interceptors if tracing else (),
    )
    with ThreadPoolExecutor(max_workers=4) as pool:
        worker = Worker(
            client,
            task_queue=queue,
            activities=[make_activity(config, model)],
            activity_executor=pool,
        )
        async with worker:
            logger.info(
                "explainer started",
                extra={"fields": {"task_queue": queue, "provider": config.provider.name}},
            )
            await stop.wait()
    return 0


def main() -> int:
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s %(message)s")
    logger = logging.getLogger("ajs.explainer")

    async def run() -> int:
        stop = asyncio.Event()
        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            loop.add_signal_handler(sig, stop.set)
        return await serve(stop, logger)

    try:
        return asyncio.run(run())
    except (SafeError, ValueError) as exc:
        logger.error("explainer failed to start: %s", exc)
        return 1


if __name__ == "__main__":
    sys.exit(main())
