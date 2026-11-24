"""The helpers of the end-to-end checkers in deploy/ (synthetic payloads)."""

from __future__ import annotations

import json
import sys
import threading
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, ClassVar

import pytest

DEPLOY = Path(__file__).resolve().parents[3] / "deploy"
if str(DEPLOY) not in sys.path:
    sys.path.insert(0, str(DEPLOY))

import e2e_common as ec  # noqa: E402
import e2e_examples as ex  # noqa: E402
import e2e_mcp as em  # noqa: E402

RUN = "0190a1b2-0000-7000-8000-000000000001"


@pytest.mark.parametrize(
    ("raw", "want"),
    [
        ("RUN_STATUS_SUCCEEDED", "succeeded"),
        ("TASK_RUN_STATUS_WAITING", "waiting"),
        ("RUN_TRIGGER_SCHEDULE", "schedule"),
        ("FAILURE_CLASS_TOOL_ERROR", "tool_error"),
        ("APPROVAL_STATUS_APPROVED", "approved"),
        ("succeeded", "succeeded"),
        (None, ""),
    ],
)
def test_short(raw: object, want: str) -> None:
    assert ec.short(raw) == want


def priced(i: int, o: int) -> dict[str, Any]:
    pusd = i * ec.INPUT_PUSD_PER_TOKEN + o * ec.OUTPUT_PUSD_PER_TOKEN
    return {"input_tokens": i, "output_tokens": o, "cost_pusd": pusd}


def test_usage_reads_every_interface() -> None:
    api = {
        "inputTokens": "20",
        "outputTokens": "4",
        "costPusd": "120000000",
        "costUsd": "0.00012",
        "costComplete": True,
    }
    cli = {
        "input_tokens": 20,
        "output_tokens": 4,
        "cost_pusd": 120_000_000,
        "cost_usd": "0.00012",
        "cost_complete": True,
    }
    assert ec.usage(api) == ec.usage(cli) == ec.Usage(20, 4, 120_000_000, "0.00012", True)
    assert ec.usage(None) is None
    assert ec.usage({"costComplete": True}) is None


@pytest.mark.parametrize(
    ("u", "problems"),
    [
        (ec.Usage(20, 4, 120_000_000, "0.00012", True), []),
        (ec.Usage(20, 4, 120_000_000, "0.000120", True), []),
        (ec.Usage(20, 4, 120_000_000, "0.00012", False), ["cost_complete is false"]),
        (ec.Usage(20, 4, 60_000_000, "0.00006", True), ["cost_pusd 60000000, want 120000000"]),
        (ec.Usage(20, 4, 120_000_000, "0.0012", True), ["is not cost_pusd"]),
        (ec.Usage(20, 0, 60_000_000, "0.00006", True), ["want both > 0"]),
        (None, ["no usage recorded"]),
    ],
)
def test_usage_problems(u: ec.Usage | None, problems: list[str]) -> None:
    got = ec.usage_problems(u)
    assert len(got) == len(problems)
    for want, msg in zip(problems, got, strict=True):
        assert want in msg


def test_total_problems() -> None:
    rows = ec.task_rows(
        [
            {
                "task_id": "a",
                "status": "succeeded",
                "usage": {**priced(10, 2), "cost_complete": True},
            },
            {
                "task_id": "b",
                "status": "succeeded",
                "usage": {**priced(5, 1), "cost_complete": True},
            },
            {"task_id": "c", "status": "succeeded"},
        ]
    )
    good = ec.usage({**priced(15, 3), "cost_usd": cost_usd(15, 3), "cost_complete": True})
    assert ec.total_problems(good, rows) == []
    off = ec.usage({**priced(15, 4), "cost_usd": cost_usd(15, 4), "cost_complete": True})
    assert "want the sum of the attempts" in ec.total_problems(off, rows)[0]
    assert ec.total_problems(None, rows) == ["no run total"]


@pytest.mark.parametrize("usd", ["", "x", "0.0001", "0.000090001"])
def test_total_problems_checks_the_usd_string(usd: str) -> None:
    rows = ec.task_rows(
        [{"task_id": "a", "status": "succeeded", "usage": {**priced(10, 2), "cost_complete": True}}]
    )
    total = ec.usage({**priced(10, 2), "cost_usd": usd, "cost_complete": True})
    problems = ec.total_problems(total, rows)
    assert len(problems) == 1 and "total cost_usd" in problems[0]


@pytest.mark.parametrize(
    ("usd", "pusd", "want"),
    [("0.00009", 90_000_000, True), ("0.000090", 90_000_000, True), ("0.0009", 90_000_000, False)],
)
def test_usd_matches(usd: str, pusd: int, want: bool) -> None:
    assert ec.usd_matches(usd, pusd) is want


def test_task_rows_and_run_view_from_api_and_cli() -> None:
    api = ec.task_rows(
        [
            {
                "taskId": "prepare_order",
                "attempt": 1,
                "status": "TASK_RUN_STATUS_SUCCEEDED",
                "outputs": {"sku": "S"},
                "reusedFromRunId": RUN,
            },
            {"taskId": "lookup", "status": "TASK_RUN_STATUS_FAILED", "errorType": "ToolError"},
        ]
    )
    cli = ec.task_rows(
        [
            {
                "task_id": "prepare_order",
                "attempt": 1,
                "status": "succeeded",
                "outputs": {"sku": "S"},
                "reused_from_run_id": RUN,
            },
            {"task_id": "lookup", "attempt": 1, "status": "failed", "error_type": "ToolError"},
        ]
    )
    assert api == cli
    assert ec.run_view(
        {"id": RUN, "status": "RUN_STATUS_FAILED", "trigger": "RUN_TRIGGER_API"}
    ) == (ec.run_view({"run_id": RUN, "status": "failed", "trigger": "api"}))


def test_by_task_orders_attempts() -> None:
    rows = ec.task_rows(
        [
            {"task_id": "lookup", "attempt": 2, "status": "succeeded"},
            {"task_id": "lookup", "attempt": 1, "status": "failed"},
        ]
    )
    assert [r.attempt for r in ec.by_task(rows)["lookup"]] == [1, 2]


def test_sse_messages() -> None:
    body = (
        'event: message\nid: 1\ndata: {"jsonrpc":"2.0","id":1,\ndata: "result":{}}\n\n'
        "data: not json\n\n"
        'data: {"id":2}'
    )
    assert ec.sse_messages(body) == [{"jsonrpc": "2.0", "id": 1, "result": {}}, {"id": 2}]


def test_wait_until() -> None:
    calls = iter([None, None, "done"])
    assert ec.wait_until("x", lambda: next(calls), timeout=5, interval=0) == "done"
    with pytest.raises(TimeoutError):
        ec.wait_until("never", lambda: None, timeout=0, interval=0)


def test_reply_for_and_tool_result() -> None:
    body = json.dumps({"jsonrpc": "2.0", "id": 3, "result": {"structuredContent": {"ok": 1}}})
    assert em.tool_result(em.reply_for(body, "application/json", 3)) == {"ok": 1}
    sse = 'data: {"id": 4, "result": {"content": [{"type": "text", "text": "{\\"ok\\": 2}"}]}}\n\n'
    assert em.tool_result(em.reply_for(sse, "text/event-stream", 4)) == {"ok": 2}
    with pytest.raises(em.MCPError, match="no response"):
        em.reply_for(body, "application/json", 9)
    err = {"result": {"isError": True, "content": [{"type": "text", "text": "not_found"}]}}
    with pytest.raises(em.MCPError, match="not_found"):
        em.tool_result(err)


class FakeMCP(BaseHTTPRequestHandler):
    """Answers initialize with a session id, then tool calls as SSE."""

    seen: ClassVar[list[tuple[str, str, dict[str, Any]]]] = []

    def do_POST(self) -> None:
        msg = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        FakeMCP.seen.append(
            (self.headers.get("Authorization", ""), self.headers.get("Mcp-Session-Id", ""), msg)
        )
        if "id" not in msg:
            self.send_response(202)
            self.end_headers()
            return
        if msg["method"] == "initialize":
            data = json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": {"serverInfo": {}}})
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Mcp-Session-Id", "session-1")
        else:
            result = {"structuredContent": {"called": msg["params"]["name"]}}
            data = "data: " + json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": result})
            data += "\n\n"
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
        raw = data.encode()
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def log_message(self, format: str, *args: Any) -> None:
        return


@pytest.fixture
def mcp_url() -> Iterator[str]:
    FakeMCP.seen = []
    server = ThreadingHTTPServer(("127.0.0.1", 0), FakeMCP)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}/mcp"
    finally:
        server.shutdown()
        server.server_close()


def test_mcp_client_keeps_its_session(mcp_url: str) -> None:
    client = em.MCPClient(mcp_url, "synthetic-token")
    client.initialize()
    assert client.call("get_run", {"run_id": RUN}) == {"called": "get_run"}
    methods = [(sid, m.get("method")) for _, sid, m in FakeMCP.seen]
    assert methods == [
        ("", "initialize"),
        ("session-1", "notifications/initialized"),
        ("session-1", "tools/call"),
    ]
    assert all(auth == "Bearer synthetic-token" for auth, _, _ in FakeMCP.seen)


# ---- the example checks, on synthetic runs -------------------------------------


def research_run(total_extra: int = 0) -> ex.Run:
    rows = []
    for i in range(len(ex.SOURCES)):
        rows.append(
            {
                "task_id": f"note[{i}]",
                "attempt": 1,
                "status": "succeeded",
                "outputs": {"claim": "stub", "confidence": 0},
                "usage": {**priced(30, 6), "cost_usd": cost_usd(30, 6), "cost_complete": True},
            }
        )
    rows.append(
        {
            "task_id": "summary",
            "attempt": 1,
            "status": "succeeded",
            "outputs": {"summary": "stub"},
            "usage": {**priced(12, 2), "cost_usd": cost_usd(12, 2), "cost_complete": True},
        }
    )
    rows.append(
        {
            "task_id": "report",
            "attempt": 1,
            "status": "succeeded",
            "outputs": {"topic": "t", "sources_read": 3, "summary": "stub"},
        }
    )
    total = ec.usage(
        {
            **priced(102 + total_extra, 20),
            "cost_usd": cost_usd(102 + total_extra, 20),
            "cost_complete": True,
        }
    )
    return ex.Run(ec.run_view({"run_id": RUN, "status": "succeeded"}), ec.task_rows(rows), total)


def cost_usd(i: int, o: int) -> str:
    from decimal import Decimal

    pusd = i * ec.INPUT_PUSD_PER_TOKEN + o * ec.OUTPUT_PUSD_PER_TOKEN
    return str(Decimal(pusd).scaleb(-12))


def test_check_research_passes_a_good_run() -> None:
    c = ec.Checks()
    ex.check_research(c, "research/test", research_run(), "t")
    assert c.failures == []


def test_check_research_catches_a_wrong_total() -> None:
    c = ec.Checks()
    ex.check_research(c, "research/test", research_run(total_extra=1), "t")
    assert len(c.failures) == 1 and "run total" in c.failures[0]


def test_check_explanation() -> None:
    good = {
        "classification": "tool_error",
        "failed_tasks": [
            {
                "task_id": "lookup",
                "classification": "tool_error",
                "attempts": 3,
                "history": [{}, {}, {}],
            }
        ],
    }
    c = ec.Checks()
    ex.check_explanation(c, "flaky_tool/test", good)
    assert c.failures == []
    c = ec.Checks()
    ex.check_explanation(c, "flaky_tool/test", {**good, "classification": "code_exception"})
    assert len(c.failures) == 1


class FakeWebhook(BaseHTTPRequestHandler):
    """Starts a run for the right secret; refuses anything else like the API."""

    SECRET = "ajsw_synthetic-secret"

    def do_POST(self) -> None:
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        if self.headers.get("Ajs-Webhook-Secret") != self.SECRET:
            self.answer(401, b'{"code":"unauthenticated","message":"unauthenticated"}')
        elif "topic" not in json.loads(body):
            self.answer(400, b"not json")
        else:
            self.answer(200, json.dumps({"runId": RUN}).encode())

    def answer(self, status: int, body: bytes) -> None:
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args: Any) -> None:
        pass


@pytest.fixture
def webhook_url() -> Iterator[str]:
    server = ThreadingHTTPServer(("127.0.0.1", 0), FakeWebhook)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}/webhooks/v1/e2e-jobs/hook"
    finally:
        server.shutdown()
        server.server_close()


def test_post_json_returns_error_statuses(webhook_url: str) -> None:
    secret = {"Ajs-Webhook-Secret": FakeWebhook.SECRET}
    assert ec.post_json(webhook_url, {"topic": "t"}, secret) == (200, {"runId": RUN})
    status, out = ec.post_json(webhook_url, {"topic": "t"})
    assert (status, out["code"]) == (401, "unauthenticated")
    assert ec.post_json(webhook_url, {}, secret) == (400, {"body": "not json"})


def test_trigger_command() -> None:
    temporal = "docker compose -f '/synthetic dir/compose.yaml' -p ajs exec -T temporal temporal"
    assert ex.trigger_command(temporal, "ajs-ns-job") == [
        "docker",
        "compose",
        "-f",
        "/synthetic dir/compose.yaml",
        "-p",
        "ajs",
        "exec",
        "-T",
        "temporal",
        "temporal",
        "schedule",
        "trigger",
        "--schedule-id",
        "ajs-ns-job",
        "--overlap-policy",
        "AllowAll",
    ]
