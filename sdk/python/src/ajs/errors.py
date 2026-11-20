"""Errors raised while defining and building jobs, and by agent tasks."""

from __future__ import annotations

import re
from collections.abc import Sequence
from typing import ClassVar, Final

_SAFE_ID: Final = re.compile(r"^[A-Za-z0-9_.:-]{1,64}$")


class SafeError(Exception):
    """A failure of a model provider, a tool or agent task configuration.

    Its message is built only from safe fields: where it happened (a provider
    or tool name), a fixed description chosen by the SDK, an HTTP status, a
    provider request id and a retry delay. It never holds request or response
    bodies, prompts, completions, headers, URLs or keys, so the worker can log
    it and send it to the run index as it is.
    """

    error_type: ClassVar[str] = "AgentTaskError"
    retryable_default: ClassVar[bool] = True

    def __init__(
        self,
        source: str,
        description: str,
        *,
        status: int | None = None,
        request_id: str | None = None,
        retry_after: float | None = None,
        retryable: bool | None = None,
    ) -> None:
        self.source = source
        self.description = description
        self.status = status
        # A request id comes from the remote side: keep it only when it looks
        # like an id, so a hostile server cannot put text into our logs.
        self.request_id = request_id if request_id and _SAFE_ID.match(request_id) else None
        self.retry_after = retry_after if retry_after is not None and retry_after >= 0 else None
        self.retryable = self.retryable_default if retryable is None else retryable
        parts = [f"{source}: {description}"]
        if status is not None:
            parts.append(f"(HTTP {status})")
        if self.request_id:
            parts.append(f"[request {self.request_id}]")
        if self.retry_after is not None:
            parts.append(f"retry after {self.retry_after:g}s")
        super().__init__(" ".join(parts))


class ProviderError(SafeError):
    """A model provider call failed (transport, HTTP or response format)."""

    error_type = "ProviderError"


class RateLimited(SafeError):
    """A model provider or a tool refused a call because of a rate limit.

    The orchestrator retries these on their own, longer backoff, at least
    ``retry_after`` seconds later when the remote side gave one.
    """

    error_type = "RateLimited"


class ModelRefusal(SafeError):
    """The model refused to answer."""

    error_type = "ModelRefusal"
    retryable_default = False


class InvalidModelOutput(SafeError):
    """The model's output did not match the task's output schema."""

    error_type = "InvalidModelOutput"


class ToolError(SafeError):
    """A tool call failed or the tool reported an error."""

    error_type = "ToolError"


class ToolTimeout(SafeError):
    """A tool call timed out."""

    error_type = "ToolTimeout"


class InvalidToolArguments(SafeError):
    """A tool task's arguments did not match the tool's input schema."""

    error_type = "InvalidToolArguments"
    retryable_default = False


class UnknownTool(SafeError):
    """A tool task names a tool this deployment does not declare."""

    error_type = "UnknownTool"
    retryable_default = False


class AgentConfigError(SafeError):
    """The deployment's provider, price or tool configuration is invalid."""

    error_type = "AgentConfigError"
    retryable_default = False


class SpecError(ValueError):
    """A job definition is invalid.

    ``problems`` lists every problem found, one line each, so a single build
    reports all of them at once.
    """

    def __init__(self, problems: Sequence[str], *, job: str | None = None) -> None:
        self.problems = list(problems)
        self.job = job
        if job is None:
            message = "; ".join(self.problems)
        else:
            lines = "\n".join(f"  - {p}" for p in self.problems)
            count = len(self.problems)
            noun = "problem" if count == 1 else "problems"
            message = f"job {job!r} is invalid ({count} {noun}):\n{lines}"
        super().__init__(message)
