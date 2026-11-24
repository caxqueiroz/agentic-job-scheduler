"""Helpers shared by the end-to-end checkers. Standard library only.

The API (Connect JSON), the ajs command line (--json) and the MCP server
describe runs with different field names: camelCase with enum names and
int64 values as strings for the API, snake_case with lower-case names for
the others. ``run_view`` and ``task_rows`` turn each into the same shape so
one set of checks covers every interface.
"""

from __future__ import annotations

import contextlib
import json
import time
import urllib.error
import urllib.request
from collections.abc import Callable, Iterable, Mapping
from dataclasses import dataclass, field
from decimal import Decimal, InvalidOperation
from typing import Any, TypeVar

#: Prices of the examples' model in examples/prices.json, in pico-USD per
#: token: 3.00 and 15.00 USD per million tokens.
INPUT_PUSD_PER_TOKEN = 3_000_000
OUTPUT_PUSD_PER_TOKEN = 15_000_000

TERMINAL = {"succeeded", "failed", "cancelled"}

#: A TypeVar rather than PEP 695 syntax: the checkers run on the CI host's
#: python3, which may be older than the SDK's Python.
T = TypeVar("T")


def short(value: object) -> str:
    """Return an enum name without its prefix, lower case.

    ``RUN_STATUS_SUCCEEDED`` -> ``succeeded``, ``RUN_TRIGGER_SCHEDULE`` ->
    ``schedule``, ``FAILURE_CLASS_TOOL_ERROR`` -> ``tool_error``; names that
    are already short stay as they are.
    """
    text = str(value or "")
    for marker in ("_STATUS_", "_TRIGGER_", "_CLASS_"):
        if marker in text:
            return text.split(marker, 1)[1].lower()
    return text.lower()


def _get(d: Mapping[str, Any], *names: str) -> Any:
    for n in names:
        if n in d:
            return d[n]
    return None


@dataclass(frozen=True)
class Usage:
    input_tokens: int
    output_tokens: int
    cost_pusd: int
    cost_usd: str
    cost_complete: bool


def usage(raw: Mapping[str, Any] | None) -> Usage | None:
    """Normalise a usage object from any interface; None when absent or empty."""
    if not raw:
        return None
    u = Usage(
        input_tokens=int(_get(raw, "inputTokens", "input_tokens") or 0),
        output_tokens=int(_get(raw, "outputTokens", "output_tokens") or 0),
        cost_pusd=int(_get(raw, "costPusd", "cost_pusd") or 0),
        cost_usd=str(_get(raw, "costUsd", "cost_usd") or ""),
        cost_complete=bool(_get(raw, "costComplete", "cost_complete")),
    )
    if u.input_tokens == 0 and u.output_tokens == 0 and u.cost_pusd == 0:
        return None
    return u


@dataclass(frozen=True)
class Row:
    """One task attempt, whichever interface reported it."""

    task_id: str
    attempt: int
    status: str
    outputs: dict[str, Any] = field(default_factory=dict)
    usage: Usage | None = None
    reused_from: str = ""
    error_type: str = ""


def task_rows(raw: Iterable[Mapping[str, Any]]) -> list[Row]:
    out = []
    for t in raw:
        out.append(
            Row(
                task_id=str(_get(t, "taskId", "task_id")),
                attempt=int(_get(t, "attempt") or 1),
                status=short(_get(t, "status")),
                outputs=dict(_get(t, "outputs") or {}),
                usage=usage(_get(t, "usage")),
                reused_from=str(_get(t, "reusedFromRunId", "reused_from_run_id") or ""),
                error_type=str(_get(t, "errorType", "error_type") or ""),
            )
        )
    return out


def by_task(rows: Iterable[Row]) -> dict[str, list[Row]]:
    """Attempts by task row id (``note[1]`` for a fan-out item), oldest first."""
    out: dict[str, list[Row]] = {}
    for r in rows:
        out.setdefault(r.task_id, []).append(r)
    for attempts in out.values():
        attempts.sort(key=lambda r: r.attempt)
    return out


@dataclass(frozen=True)
class RunView:
    run_id: str
    status: str
    trigger: str
    retry_of: str = ""
    retry_from: str = ""


def run_view(raw: Mapping[str, Any]) -> RunView:
    return RunView(
        run_id=str(_get(raw, "id", "run_id")),
        status=short(_get(raw, "status")),
        trigger=short(_get(raw, "trigger")),
        retry_of=str(_get(raw, "retryOfRunId", "retry_of_run_id") or ""),
        retry_from=str(_get(raw, "retryFromTaskId", "retry_from_task_id") or ""),
    )


def usd_matches(cost_usd: str, cost_pusd: int) -> bool:
    """Whether the decimal USD string is exactly ``cost_pusd`` pico-USD."""
    try:
        return bool(cost_usd) and Decimal(cost_usd) == Decimal(cost_pusd).scaleb(-12)
    except InvalidOperation:
        return False


def expected_cost_pusd(u: Usage) -> int:
    return u.input_tokens * INPUT_PUSD_PER_TOKEN + u.output_tokens * OUTPUT_PUSD_PER_TOKEN


def usage_problems(u: Usage | None) -> list[str]:
    """What is wrong with one llm attempt's usage under examples/prices.json."""
    if u is None:
        return ["no usage recorded"]
    problems = []
    if u.input_tokens <= 0 or u.output_tokens <= 0:
        problems.append(f"tokens {u.input_tokens} in / {u.output_tokens} out, want both > 0")
    if not u.cost_complete:
        problems.append("cost_complete is false")
    want = expected_cost_pusd(u)
    if u.cost_pusd != want:
        problems.append(f"cost_pusd {u.cost_pusd}, want {want}")
    if not usd_matches(u.cost_usd, u.cost_pusd):
        problems.append(f"cost_usd {u.cost_usd!r} is not cost_pusd {u.cost_pusd} in USD")
    return problems


def total_problems(total: Usage | None, rows: Iterable[Row]) -> list[str]:
    """What is wrong with a run's total usage given its attempts."""
    used = [r.usage for r in rows if r.usage is not None]
    if total is None:
        return ["no run total"]
    want = (
        sum(u.input_tokens for u in used),
        sum(u.output_tokens for u in used),
        sum(u.cost_pusd for u in used),
    )
    got = (total.input_tokens, total.output_tokens, total.cost_pusd)
    problems = []
    if got != want:
        problems.append(f"total (in, out, pusd) {got}, want the sum of the attempts {want}")
    if total.cost_pusd <= 0:
        problems.append("total cost is zero")
    if not total.cost_complete:
        problems.append("total cost_complete is false")
    if not usd_matches(total.cost_usd, total.cost_pusd):
        problems.append(
            f"total cost_usd {total.cost_usd!r} is not cost_pusd {total.cost_pusd} in USD"
        )
    return problems


def sse_messages(body: str) -> list[Any]:
    """Return the JSON data of each server-sent event in ``body``."""
    out: list[Any] = []
    data: list[str] = []
    for line in [*body.splitlines(), ""]:
        if line.startswith("data:"):
            data.append(line[5:].lstrip(" "))
        elif not line and data:
            with contextlib.suppress(ValueError):
                out.append(json.loads("\n".join(data)))
            data = []
    return out


def wait_until(  # noqa: UP047 (see T)
    what: str, probe: Callable[[], T | None], timeout: float, interval: float = 1.0
) -> T:
    """Call ``probe`` until it returns a value other than None."""
    deadline = time.monotonic() + timeout
    while True:
        got = probe()
        if got is not None:
            return got
        if time.monotonic() >= deadline:
            raise TimeoutError(f"{what}: not done within {timeout:.0f}s")
        time.sleep(interval)


class Checks:
    """Collects ok/FAIL lines, each prefixed with its cell (e.g. research/api)."""

    def __init__(self) -> None:
        self.failures: list[str] = []
        self.passed = 0

    def expect(self, cell: str, ok: bool, what: str) -> bool:
        print(("ok   " if ok else "FAIL ") + f"{cell}: {what}", flush=True)
        if ok:
            self.passed += 1
        else:
            self.failures.append(f"{cell}: {what}")
        return ok


class APIClient:
    """Connect JSON over HTTP with a bearer token."""

    def __init__(self, base: str, token: str) -> None:
        self.base = base.rstrip("/")
        self.token = token

    def call(self, procedure: str, body: Mapping[str, Any]) -> dict[str, Any]:
        req = urllib.request.Request(
            f"{self.base}/{procedure}",
            data=json.dumps(body).encode(),
            method="POST",
            headers={
                "Content-Type": "application/json",
                "Authorization": f"Bearer {self.token}",
            },
        )
        try:
            with urllib.request.urlopen(req, timeout=30) as resp:
                out: dict[str, Any] = json.loads(resp.read() or b"{}")
                return out
        except urllib.error.HTTPError as exc:
            raise RuntimeError(f"{procedure}: HTTP {exc.code}: {exc.read().decode()}") from None


def http_json(url: str, body: Mapping[str, Any] | None = None) -> dict[str, Any]:
    """GET (or POST ``body`` to) a plain JSON endpoint, such as the synthetic tool."""
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, method="GET" if body is None else "POST")
    req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=10) as resp:
        out: dict[str, Any] = json.loads(resp.read())
        return out


def post_json(
    url: str, body: Mapping[str, Any], headers: Mapping[str, str] | None = None
) -> tuple[int, dict[str, Any]]:
    """POST ``body`` as JSON; return the HTTP status and the parsed answer.

    Unlike :func:`http_json`, an error status is returned, not raised, so a
    caller can check that a request is refused.
    """
    req = urllib.request.Request(url, data=json.dumps(body).encode(), method="POST")
    req.add_header("Content-Type", "application/json")
    for name, value in (headers or {}).items():
        req.add_header(name, value)
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            return resp.status, json.loads(resp.read() or b"{}")
    except urllib.error.HTTPError as exc:
        raw = exc.read()
        try:
            out: dict[str, Any] = json.loads(raw or b"{}")
        except ValueError:
            out = {"body": raw.decode(errors="replace")}
        return exc.code, out
