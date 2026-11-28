"""The end-to-end examples in the repository's examples/ directory."""

from __future__ import annotations

import importlib
import json
import threading
import urllib.error
import urllib.request
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import pytest

import ajs
from ajs.tools import Tools
from ajs.usage import PriceTable

EXAMPLES = Path(__file__).resolve().parents[3] / "examples"

#: module -> job name
JOBS = {
    "examples.research": "research",
    "examples.approval_pipeline": "approval_pipeline",
    "examples.scheduled": "digest",
    "examples.flaky": "flaky_tool",
    "examples.client_reports": "client_reports",
    "examples.catalogue": "catalogue",
}


def spec(module: str) -> dict[str, Any]:
    doc: dict[str, Any] = ajs.build(importlib.import_module(module)).document
    return doc


def tasks(module: str) -> dict[str, dict[str, Any]]:
    return {t["id"]: t for t in spec(module)["tasks"]}


@pytest.mark.parametrize(("module", "job"), sorted(JOBS.items()))
def test_every_example_builds(module: str, job: str) -> None:
    built = ajs.build(importlib.import_module(module))
    assert built.name == job
    assert built.version.startswith("sha256:")
    for t in built.document["tasks"]:
        if t["kind"] not in ("TASK_KIND_APPROVAL", "TASK_KIND_EVENT"):
            assert t["function"].startswith(module + ":")


def test_research_fans_out_llm_tasks_then_summarises() -> None:
    ts = tasks("examples.research")
    note = ts["note"]
    assert note["kind"] == "TASK_KIND_LLM"
    assert note["config"]["model"] == "stub-model"
    assert note["fanOut"]["itemInput"] == "source"
    assert note["fanOut"]["items"] == {"jobInput": {"field": "sources"}}
    assert note["fanOut"]["maxParallel"] == 2
    assert ts["summary"]["kind"] == "TASK_KIND_LLM"
    assert ts["summary"]["inputs"]["claims"] == {"taskOutput": {"task": "note", "output": "claim"}}
    assert ts["report"]["inputs"]["text"] == {
        "taskOutput": {"task": "summary", "output": "summary"}
    }


def test_approval_pipeline_branches_on_the_decision() -> None:
    doc = spec("examples.approval_pipeline")
    ts = {t["id"]: t for t in doc["tasks"]}
    assert ts["review"]["kind"] == "TASK_KIND_APPROVAL"
    edges = {(e["from"], e["to"]): e.get("condition") for e in doc["edges"]}
    assert ("prepare", "review") in edges
    assert edges[("review", "publish")] is not None
    assert edges[("review", "notify")] is not None
    assert edges[("review", "publish")] != edges[("review", "notify")]


def test_client_reports_waits_for_the_close_event_then_builds() -> None:
    doc = spec("examples.client_reports")
    ts = {t["id"]: t for t in doc["tasks"]}
    assert ts["month_end_close"]["kind"] == "TASK_KIND_EVENT"
    assert ts["month_end_close"]["config"]["name"] == "month_end_close"
    assert ts["build_reports"]["inputs"]["period"] == {
        "taskOutput": {"task": "month_end_close", "output": "body"}
    }
    assert {(e["from"], e["to"]) for e in doc["edges"]} == {("month_end_close", "build_reports")}
    assert doc["schedule"]["calendar"] == "br"


def test_catalogue_is_late_after_two_hours_and_binds_the_delay() -> None:
    doc = spec("examples.catalogue")
    assert doc["lateAfter"] == "7200s"
    assert doc["schedule"]["calendar"] == "br"
    ts = {t["id"]: t for t in doc["tasks"]}
    assert ts["resolve_entities"]["inputs"]["delay_seconds"] == {
        "jobInput": {"field": "delay_seconds"}
    }
    assert {(e["from"], e["to"]) for e in doc["edges"]} == {
        ("resolve_entities", "refresh_catalogue")
    }


def test_digest_runs_every_minute_with_empty_inputs() -> None:
    doc = spec("examples.scheduled")
    assert doc["schedule"] == {"cron": "* * * * *", "timezone": "UTC"}
    assert doc["inputSchema"] == {"type": "object"}
    compose = importlib.import_module("examples.scheduled").compose
    assert compose(items=3) == {"digest": "3 items today"}


def test_flaky_tool_retries_the_tool_after_an_upstream_task() -> None:
    doc = spec("examples.flaky")
    ts = {t["id"]: t for t in doc["tasks"]}
    assert doc["edges"] == [{"from": "prepare_order", "to": "lookup"}]
    lookup = ts["lookup"]
    assert lookup["kind"] == "TASK_KIND_TOOL"
    assert lookup["config"] == {"tool": "inventory.lookup"}
    assert lookup["retry"]["maximumAttempts"] == 3
    assert lookup["idempotency"] == {"mode": "IDEMPOTENCY_MODE_KEYED", "key": "{run_id}-{task_id}"}
    assert ts["prepare_order"]["kind"] == "TASK_KIND_PYTHON"


def test_research_report_counts_the_claims() -> None:
    report = importlib.import_module("examples.research").report
    got = report(topic="tides", claims=["a", "b"], text="synthetic")
    assert got == {"topic": "tides", "sources_read": 2, "summary": "synthetic"}


def test_tools_and_prices_files_load() -> None:
    tools = Tools.from_file(EXAMPLES / "tools.json")
    tool = tools.get("inventory.lookup")
    assert tool.kind == "http"
    assert tool.url == "http://flaky-tool:8099/lookup"
    prices = PriceTable.from_file(EXAMPLES / "prices.json")
    assert prices.get("stub-model") is not None


# ---- the synthetic inventory tool ------------------------------------------


@pytest.fixture
def tool_url() -> Iterator[str]:
    server_mod = importlib.import_module("examples.flaky_tool_server")
    server = server_mod.serve(host="127.0.0.1", port=0)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}"
    finally:
        server.shutdown()
        server.server_close()


def post(url: str, body: dict[str, Any], key: str | None = None) -> tuple[int, dict[str, Any]]:
    req = urllib.request.Request(url, data=json.dumps(body).encode(), method="POST")
    req.add_header("Content-Type", "application/json")
    if key is not None:
        req.add_header("Idempotency-Key", key)
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            return resp.status, json.loads(resp.read())
    except urllib.error.HTTPError as exc:
        return exc.code, json.loads(exc.read())


def get(url: str) -> dict[str, Any]:
    with urllib.request.urlopen(url, timeout=5) as resp:
        out: dict[str, Any] = json.loads(resp.read())
        return out


def args(mode: str, fail_first: int = 0, sku: str = "SKU-1") -> dict[str, Any]:
    return {"sku": sku, "quantity": 2, "fail_first": fail_first, "mode": mode}


def test_tool_fails_the_first_calls_of_a_key(tool_url: str) -> None:
    lookup = f"{tool_url}/lookup"
    assert post(lookup, args("flaky", 2), "run-a")[0] == 503
    assert post(lookup, args("flaky", 2), "run-a")[0] == 503
    assert post(lookup, args("flaky", 2), "run-a") == (
        200,
        {"sku": "SKU-1", "available": 7, "calls": 3},
    )
    # Another key starts its own count.
    assert post(lookup, args("flaky", 1), "run-b")[0] == 503
    assert get(f"{tool_url}/calls") == {"calls": {"run-a": 3, "run-b": 1}}


def test_broken_tool_fails_until_its_sku_is_healed(tool_url: str) -> None:
    lookup = f"{tool_url}/lookup"
    for _ in range(3):
        assert post(lookup, args("broken", sku="SKU-B"), "run-c")[0] == 503
    assert post(lookup, args("broken", sku="SKU-OTHER"), "run-d")[0] == 503
    assert post(f"{tool_url}/heal", {"sku": "SKU-B"}) == (200, {"healed": "SKU-B"})
    status, body = post(lookup, args("broken", sku="SKU-B"), "run-e")
    assert (status, body["calls"]) == (200, 1)
    # Healing is per SKU.
    assert post(lookup, args("broken", sku="SKU-OTHER"), "run-d")[0] == 503


@pytest.mark.parametrize(
    ("path", "body", "key"),
    [("/lookup", args("flaky"), None), ("/heal", {}, None), ("/nope", {}, "k")],
)
def test_tool_refuses_bad_requests(
    tool_url: str, path: str, body: dict[str, Any], key: str | None
) -> None:
    assert post(f"{tool_url}{path}", body, key)[0] in (400, 404)


def test_client_reports_needs_an_event_body_with_a_period() -> None:
    build = importlib.import_module("examples.client_reports").build_reports
    for body in (None, "2026-11", {"month": "2026-11"}):
        msg = 'event month_end_close body must be an object with "period"'
        with pytest.raises(ValueError, match=msg):
            build(period=body)
