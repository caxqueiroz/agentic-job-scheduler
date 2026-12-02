"""End-to-end checks of the example jobs in examples/, through the API, the
ajs command line and the MCP server (see `bash deploy/smoke.sh e2e-jobs`).

Usage:
  AJS_E2E_TOKEN=<admin token> python3 -I deploy/e2e_examples.py \\
      --api URL --mcp URL --tool URL --ajs PATH --python CMD --spec-dir DIR --repo DIR \\
      --namespace NAME --temporal CMD --slack URL

--namespace is the token's namespace (webhook paths name it). --temporal is
the command line of a Temporal CLI that reaches the stack's Temporal (for
example `docker compose ... exec -T temporal temporal`); the suite uses it to
trigger the digest schedule at once instead of waiting for its next cron tick.
--slack is the fake Slack's address (deploy/fake_slack.py): the suite sets a
webhook for the namespace, runs the late cells and waits for the late alert.

<spec dir> holds research.json, approval_pipeline.json, digest.json,
flaky_tool.json, client_reports.json and catalogue.json (from `ajs spec`).
The worker serving the examples must use the token's namespace, the stub
provider, examples/prices.json and examples/tools.json.

Every example runs through every interface (12 cells), plus Slack alerts, a webhook-started
research run; the checks print one ok/FAIL line each, prefixed with the cell.
Synthetic data only.
"""

from __future__ import annotations

import argparse
import functools
import json
import os
import shlex
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable, Mapping
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

from e2e_common import (
    TERMINAL,
    APIClient,
    Checks,
    Row,
    RunView,
    by_task,
    http_json,
    post_json,
    run_view,
    short,
    task_rows,
    total_problems,
    usage,
    usage_problems,
    wait_until,
)
from e2e_mcp import MCPClient

RUN_TIMEOUT = 180.0
JOBS = ("digest", "research", "approval_pipeline", "flaky_tool")
MODULES = {
    "research": "examples.research",
    "approval_pipeline": "examples.approval_pipeline",
    "digest": "examples.scheduled",
    "flaky_tool": "examples.flaky",
}
SOURCES = ["synthetic source one", "synthetic source two", "synthetic source three"]


# ---- what a finished run looks like, whichever interface reported it -------


class Run:
    """A finished (or waiting) run, normalised."""

    def __init__(
        self,
        view: RunView,
        rows: list[Row],
        total: Any = None,
        approvals: list[dict[str, Any]] | None = None,
    ) -> None:
        self.view = view
        self.rows = rows
        self.tasks = by_task(rows)
        self.total = total
        self.approvals = approvals or []

    def last(self, task: str) -> Row | None:
        attempts = self.tasks.get(task, [])
        return attempts[-1] if attempts else None


def check_research(c: Checks, cell: str, run: Run, topic: str) -> None:
    c.expect(cell, run.view.status == "succeeded", f"run succeeded ({run.view.status})")
    for i in range(len(SOURCES)):
        row = run.last(f"note[{i}]")
        ok = (
            row is not None
            and row.status == "succeeded"
            and isinstance(row.outputs.get("claim"), str)
            and isinstance(row.outputs.get("confidence"), int | float)
        )
        c.expect(cell, ok, f"note[{i}] succeeded with a claim and a confidence")
    c.expect(cell, not run.tasks.get(f"note[{len(SOURCES)}]"), "one note per source, no more")
    summary = run.last("summary")
    c.expect(
        cell,
        summary is not None
        and summary.status == "succeeded"
        and isinstance(summary.outputs.get("summary"), str),
        "summary succeeded with a summary",
    )
    report = run.last("report")
    want = {
        "topic": topic,
        "sources_read": len(SOURCES),
        "summary": summary.outputs.get("summary") if summary else None,
    }
    c.expect(
        cell,
        report is not None and report.outputs == want,
        f"report is {want} (got {report.outputs if report else None})",
    )
    llm = [r for r in run.rows if r.task_id.startswith("note[") or r.task_id == "summary"]
    for r in llm:
        problems = usage_problems(r.usage)
        c.expect(
            cell,
            not problems,
            f"{r.task_id}#{r.attempt} cost is exact {problems or ''}",
        )
    problems = total_problems(run.total, run.rows)
    c.expect(cell, not problems, f"run total is the sum of its attempts {problems or ''}")


def check_approved(c: Checks, cell: str, run: Run, title: str, comment: str) -> None:
    c.expect(
        cell,
        run.view.status == "succeeded",
        f"approved run succeeded ({run.view.status})",
    )
    publish = run.last("publish")
    c.expect(
        cell,
        publish is not None
        and publish.status == "succeeded"
        and publish.outputs == {"published": f"Release notes: {title}"},
        "publish ran with the draft",
    )
    notify = run.last("notify")
    c.expect(cell, notify is None or notify.status == "skipped", "notify did not run")
    review = run.last("review")
    c.expect(
        cell,
        review is not None and review.outputs.get("approved") is True,
        "review output approved is true",
    )
    if run.approvals:
        a = run.approvals[0]
        c.expect(
            cell,
            short(a.get("status")) == "approved" and a.get("comment") == comment,
            f"approval recorded as approved with the comment ({a.get('status')})",
        )


def check_rejected(c: Checks, cell: str, run: Run, reason: str) -> None:
    c.expect(
        cell,
        run.view.status == "succeeded",
        f"rejected run succeeded ({run.view.status})",
    )
    notify = run.last("notify")
    c.expect(
        cell,
        notify is not None
        and notify.status == "succeeded"
        and notify.outputs == {"notified": reason},
        "notify ran with the reason",
    )
    publish = run.last("publish")
    c.expect(cell, publish is None or publish.status == "skipped", "publish did not run")
    if run.approvals:
        a = run.approvals[0]
        c.expect(
            cell,
            short(a.get("status")) == "rejected" and a.get("comment") == reason,
            "approval recorded as rejected with the reason",
        )


def check_digest(c: Checks, cell: str, run: Run, trigger: str) -> None:
    c.expect(cell, run.view.trigger == trigger, f"trigger is {trigger} ({run.view.trigger})")
    c.expect(cell, run.view.status == "succeeded", f"run succeeded ({run.view.status})")
    compose = run.last("compose")
    c.expect(
        cell,
        compose is not None and compose.outputs == {"digest": "3 items today"},
        "compose made the digest",
    )


def check_flaky_ok(c: Checks, cell: str, run: Run, sku: str) -> None:
    c.expect(cell, run.view.status == "succeeded", f"flaky run succeeded ({run.view.status})")
    attempts = run.tasks.get("lookup", [])
    statuses = [r.status for r in attempts]
    c.expect(
        cell,
        statuses == ["failed", "failed", "succeeded"],
        f"lookup failed twice, then succeeded ({statuses})",
    )
    if attempts and attempts[0].error_type:
        c.expect(cell, attempts[0].error_type == "ToolError", "failed attempts are ToolError")
    last = attempts[-1] if attempts else None
    c.expect(
        cell,
        last is not None and last.outputs == {"sku": sku, "available": 7, "calls": 3},
        f"lookup returned the tool's answer ({last.outputs if last else None})",
    )
    c.expect(cell, len(run.tasks.get("prepare_order", [])) == 1, "prepare_order ran once")


def check_explanation(c: Checks, cell: str, failed: Mapping[str, Any]) -> None:
    """Checks the explanation of a broken flaky_tool run, in the shape of
    ``ajs explain --json`` and the MCP tool explain_failure."""
    c.expect(
        cell,
        short(failed.get("classification")) == "tool_error",
        "classified tool_error",
    )
    tasks = failed.get("failed_tasks") or []
    lookup = next((t for t in tasks if t.get("task_id") == "lookup"), None)
    c.expect(cell, lookup is not None, "lookup is the failed task")
    if lookup is None:
        return
    c.expect(
        cell,
        short(lookup.get("classification")) == "tool_error",
        "lookup is a tool_error",
    )
    c.expect(cell, lookup.get("attempts") == 3, f"3 attempts ({lookup.get('attempts')})")
    c.expect(cell, len(lookup.get("history") or []) == 3, "the history has every attempt")
    c.expect(
        cell,
        all(t.get("task_id") != "prepare_order" for t in tasks),
        "prepare_order did not fail",
    )


# ---- the API ----------------------------------------------------------------


class API:
    def __init__(self, client: APIClient) -> None:
        self.c = client

    def deploy(self, job: str, spec_file: Path) -> int:
        spec = json.loads(spec_file.read_text())
        out = self.c.call(
            "ajs.v1.JobService/DeployJobVersion",
            {"jobName": job, "spec": spec, "codeRef": "local/python-worker:examples"},
        )
        version = int(out["version"]["version"])
        print(f"deployed {job} version {version}")
        return version

    def start(self, job: str, inputs: Mapping[str, Any]) -> str:
        run = self.c.call("ajs.v1.RunService/StartRun", {"jobName": job, "inputs": dict(inputs)})
        return str(run["run"]["id"])

    def get(self, run_id: str) -> Run:
        got = self.c.call("ajs.v1.RunService/GetRun", {"runId": run_id})
        return Run(
            run_view(got["run"]),
            task_rows(got.get("taskRuns", [])),
            usage(got.get("usage")),
            got.get("approvals", []),
        )

    def wait(self, run_id: str) -> Run:
        def done() -> Run | None:
            run = self.get(run_id)
            return run if run.view.status in TERMINAL else None

        return wait_until(f"run {run_id}", done, RUN_TIMEOUT)

    def wait_waiting(self, run_id: str) -> Run:
        def waiting() -> Run | None:
            run = self.get(run_id)
            if any(short(a.get("status")) == "waiting" for a in run.approvals):
                return run
            if run.view.status in TERMINAL:
                raise RuntimeError(f"run {run_id} ended before its approval: {run.view.status}")
            return None

        return wait_until(f"approval of {run_id}", waiting, RUN_TIMEOUT)

    def logs(self, run_id: str) -> set[tuple[str, str]]:
        out: set[tuple[str, str]] = set()
        token = ""
        while True:
            page = self.c.call(
                "ajs.v1.RunService/ListTaskLogs",
                {"runId": run_id, "pageSize": 500, "pageToken": token},
            )
            out |= {(x["taskRowId"], x["line"]["message"]) for x in page.get("logs", [])}
            token = page.get("nextPageToken", "")
            if not token:
                return out

    def scheduled_runs(self) -> list[dict[str, Any]]:
        out = self.c.call(
            "ajs.v1.RunService/ListRuns",
            {"jobName": "digest", "triggers": ["RUN_TRIGGER_SCHEDULE"], "pageSize": 50},
        )
        runs: list[dict[str, Any]] = out.get("runs", [])
        return runs


def api_research(c: Checks, api: API) -> None:
    cell = "research/api"
    topic = "synthetic tides"
    run = api.wait(api.start("research", {"topic": topic, "sources": SOURCES}))
    check_research(c, cell, run, topic)
    logs = api.logs(run.view.run_id)
    for i in range(len(SOURCES)):
        c.expect(
            cell,
            (f"note[{i}]", f"reading source {i}") in logs,
            f"note[{i}] logged its item",
        )
    c.expect(cell, ("summary", "summarising 3 claims") in logs, "summary logged")


def api_approval(c: Checks, api: API) -> None:
    cell = "approval_pipeline/api"
    run_id = api.start("approval_pipeline", {"title": "API notes"})
    api.wait_waiting(run_id)
    api.c.call(
        "ajs.v1.RunService/Approve",
        {"runId": run_id, "taskId": "review", "comment": "synthetic: looks right"},
    )
    check_approved(c, cell, api.wait(run_id), "API notes", "synthetic: looks right")
    run_id = api.start("approval_pipeline", {"title": "API notes again"})
    api.wait_waiting(run_id)
    api.c.call(
        "ajs.v1.RunService/Reject",
        {"runId": run_id, "taskId": "review", "comment": "synthetic: needs a date"},
    )
    check_rejected(c, cell, api.wait(run_id), "synthetic: needs a date")


def api_digest(c: Checks, api: API) -> None:
    cell = "digest/api"
    sched = api.c.call("ajs.v1.ScheduleService/GetSchedule", {"jobName": "digest"})["schedule"]
    c.expect(
        cell,
        sched.get("cron") == "* * * * *" and not sched.get("paused"),
        "deploy created the schedule, not paused",
    )
    check_digest(c, cell, api.wait(api.start("digest", {})), "api")


def api_flaky(c: Checks, api: API, tool: str) -> None:
    cell = "flaky_tool/api"
    sku = "SKU-API-1"
    run = api.wait(api.start("flaky_tool", flaky_inputs(sku, 2, "flaky")))
    check_flaky_ok(c, cell, run, sku)
    retry_from_task(c, cell, api, tool)


def flaky_inputs(sku: str, fail_first: int, mode: str) -> dict[str, Any]:
    return {"sku": sku, "quantity": 2, "fail_first": fail_first, "mode": mode}


def retry_from_task(c: Checks, cell: str, api: API, tool: str) -> None:
    sku = "SKU-API-BROKEN"
    failed = api.wait(api.start("flaky_tool", flaky_inputs(sku, 0, "broken")))
    c.expect(
        cell,
        failed.view.status == "failed",
        f"broken run failed ({failed.view.status})",
    )
    lookup = failed.tasks.get("lookup", [])
    c.expect(cell, [r.status for r in lookup] == ["failed"] * 3, "lookup failed 3 times")
    expl = api.c.call("ajs.v1.RunService/ExplainFailure", {"runId": failed.view.run_id})
    e = expl.get("explanation", {})
    ft = e.get("failedTask", {})
    c.expect(
        cell,
        ft.get("taskId") == "lookup",
        f"explanation names lookup ({ft.get('taskId')})",
    )
    c.expect(
        cell,
        short(ft.get("classification")) == "tool_error"
        and short(e.get("classification")) == "tool_error",
        "explanation classifies tool_error",
    )
    c.expect(cell, len(ft.get("history", [])) == 3, "explanation has the 3 attempts")
    c.expect(cell, "lookup" in e.get("path", []), f"path leads to lookup ({e.get('path')})")
    original = failed.last("prepare_order")

    http_json(f"{tool}/heal", {"sku": sku})
    out = api.c.call(
        "ajs.v1.RunService/RetryRun",
        {"runId": failed.view.run_id, "fromTaskId": "lookup"},
    )
    retried = api.wait(str(out["run"]["id"]))
    rid = retried.view.run_id
    c.expect(
        cell,
        retried.view.status == "succeeded",
        f"retry succeeded ({retried.view.status})",
    )
    c.expect(
        cell,
        retried.view.retry_of == failed.view.run_id and retried.view.retry_from == "lookup",
        "retry names the failed run and the task",
    )
    prep = retried.tasks.get("prepare_order", [])
    c.expect(cell, len(prep) == 1, f"prepare_order has one row in the retry ({len(prep)})")
    reused = prep[0] if prep else None
    c.expect(
        cell,
        reused is not None and reused.reused_from == failed.view.run_id,
        "prepare_order was reused from the failed run",
    )
    c.expect(
        cell,
        reused is not None
        and original is not None
        and reused.outputs == original.outputs
        and reused.outputs.get("prepared_in") == failed.view.run_id,
        "reused outputs are the original's (prepared in the failed run)",
    )
    logs = api.logs(rid)
    c.expect(
        cell,
        not any(row == "prepare_order" for row, _ in logs),
        "prepare_order did not run again",
    )
    again = retried.tasks.get("lookup", [])
    c.expect(
        cell,
        [r.status for r in again] == ["succeeded"] and again[0].outputs.get("calls") == 1,
        "lookup ran again and succeeded",
    )
    calls = http_json(f"{tool}/calls")["calls"]
    c.expect(
        cell,
        calls.get(f"{failed.view.run_id}-lookup") == 3 and calls.get(f"{rid}-lookup") == 1,
        "the tool saw 3 calls for the failed run and 1 for the retry",
    )


# ---- the command line -------------------------------------------------------


class CLI:
    def __init__(self, ajs: str, python: str, repo: Path, api: str, token: str) -> None:
        self.ajs = ajs
        self.python = python
        self.repo = repo
        self.config = tempfile.mkdtemp(prefix="ajs-e2e-cli-")
        self.env = dict(os.environ)
        self.env.update({"AJS_API_URL": api, "AJS_TOKEN": token, "AJS_CONFIG_DIR": self.config})
        self.env.pop("AJS_E2E_TOKEN", None)

    def run(self, *args: str) -> tuple[int, Any]:
        """Run ajs with --json; return the exit code and the parsed output."""
        proc = subprocess.run(
            [self.ajs, *args, "--json"],
            cwd=self.repo,
            env=self.env,
            capture_output=True,
            text=True,
            timeout=300,
            check=False,
        )
        out = proc.stdout.strip()
        if proc.returncode not in (0, 1):
            print(
                f"ajs {args[0]} exited {proc.returncode}: {proc.stderr.strip()}",
                file=sys.stderr,
            )
        if not out:
            return proc.returncode, None
        if args[0] == "logs":
            return proc.returncode, [json.loads(line) for line in out.splitlines() if line]
        return proc.returncode, json.loads(out)

    def deploy(self, job: str) -> int:
        code, out = self.run(
            "deploy",
            MODULES[job],
            "--job",
            job,
            "--code-ref",
            "local/python-worker:examples",
            "--python",
            self.python,
        )
        if code != 0 or not out:
            raise RuntimeError(f"ajs deploy {job} failed")
        return int(out["version"])

    def status(self, run_id: str) -> Run:
        code, out = self.run("status", run_id)
        if code != 0 or not out:
            raise RuntimeError(f"ajs status {run_id} failed")
        return run_from_status(out)

    def wait_waiting(self, run_id: str) -> None:
        def waiting() -> bool | None:
            run = self.status(run_id)
            review = run.last("review")
            return True if review is not None and review.status == "waiting" else None

        wait_until(f"approval of {run_id}", waiting, RUN_TIMEOUT, interval=2)

    def wait(self, run_id: str) -> Run:
        def done() -> Run | None:
            run = self.status(run_id)
            return run if run.view.status in TERMINAL else None

        return wait_until(f"run {run_id}", done, RUN_TIMEOUT, interval=2)


def run_from_status(out: Mapping[str, Any]) -> Run:
    """A run from the --json output of ajs status or ajs run --wait."""
    return Run(
        run_view(out["run"]),
        task_rows(out.get("task_runs", [])),
        usage(out.get("usage")),
    )


def cli_deploy(c: Checks, cli: CLI, job: str, api_version: int) -> None:
    v = cli.deploy(job)
    c.expect(f"{job}/cli", v > api_version, f"ajs deploy made version {v} (> {api_version})")


def cli_research(c: Checks, cli: CLI) -> None:
    cell = "research/cli"
    topic = "synthetic dunes"
    code, out = cli.run(
        "run",
        "research",
        "--input",
        json.dumps({"topic": topic, "sources": SOURCES}),
        "--wait",
        "--timeout",
        "3m",
    )
    c.expect(cell, code == 0, f"ajs run --wait exited {code}")
    if out:
        run = run_from_status(out)
        check_research(c, cell, run, topic)
        check_research(c, cell + " (status)", cli.status(run.view.run_id), topic)
        code, lines = cli.run("logs", run.view.run_id, "--task", "note", "--item", "1")
        msgs = {(x["task_row_id"], x["message"]) for x in lines or []}
        c.expect(cell, ("note[1]", "reading source 1") in msgs, "ajs logs shows note[1]")


def cli_approval(c: Checks, cli: CLI) -> None:
    cell = "approval_pipeline/cli"
    code, out = cli.run("run", "approval_pipeline", "--input", json.dumps({"title": "CLI notes"}))
    run_id = out["run_id"]
    cli.wait_waiting(run_id)
    code, dec = cli.run("approve", run_id, "review", "--comment", "synthetic: ship it")
    c.expect(
        cell,
        code == 0 and dec.get("applied") is True and dec.get("status") == "approved",
        f"ajs approve applied ({code}, {dec})",
    )
    check_approved(c, cell, cli.wait(run_id), "CLI notes", "synthetic: ship it")
    code, out = cli.run("run", "approval_pipeline", "--input", json.dumps({"title": "CLI again"}))
    run_id = out["run_id"]
    cli.wait_waiting(run_id)
    code, dec = cli.run("reject", run_id, "review", "--reason", "synthetic: too long")
    c.expect(
        cell,
        code == 0 and dec.get("applied") is True and dec.get("status") == "rejected",
        f"ajs reject applied ({code}, {dec})",
    )
    check_rejected(c, cell, cli.wait(run_id), "synthetic: too long")


def cli_digest(c: Checks, cli: CLI) -> None:
    cell = "digest/cli"
    code, out = cli.run("run", "digest", "--wait", "--timeout", "3m")
    c.expect(cell, code == 0, f"ajs run digest --wait exited {code}")
    if out:
        check_digest(c, cell, run_from_status(out), "manual")


def check_retried_from_lookup(c: Checks, cell: str, failed_id: str, retried: Run) -> None:
    """A retry from lookup succeeded, names its source and reused prepare_order."""
    c.expect(cell, retried.view.status == "succeeded", f"retry succeeded ({retried.view.status})")
    c.expect(
        cell,
        retried.view.retry_of == failed_id and retried.view.retry_from == "lookup",
        "retry names the failed run and the task",
    )
    prep = retried.tasks.get("prepare_order", [])
    c.expect(
        cell,
        len(prep) == 1 and prep[0].reused_from == failed_id,
        "prepare_order was reused from the failed run",
    )


def cli_flaky(c: Checks, cli: CLI, tool: str) -> None:
    cell = "flaky_tool/cli"
    sku = "SKU-CLI-1"
    code, out = cli.run(
        "run",
        "flaky_tool",
        "--input",
        json.dumps(flaky_inputs(sku, 2, "flaky")),
        "--wait",
        "--timeout",
        "3m",
    )
    c.expect(cell, code == 0, f"ajs run --wait of a flaky run exited {code}")
    if out:
        check_flaky_ok(c, cell, run_from_status(out), sku)
    code, out = cli.run(
        "run",
        "flaky_tool",
        "--input",
        json.dumps(flaky_inputs("SKU-CLI-BROKEN", 0, "broken")),
        "--wait",
        "--timeout",
        "3m",
    )
    c.expect(cell, code == 1, f"ajs run --wait of a broken run exited {code}, want 1")
    if out:
        failed_id = out["run"]["run_id"]
        code, expl = cli.run("explain", failed_id)
        c.expect(cell, code == 0 and expl is not None, f"ajs explain exited {code}")
        check_explanation(c, cell, expl or {})

        http_json(f"{tool}/heal", {"sku": "SKU-CLI-BROKEN"})
        code, retried = cli.run("retry", failed_id, "--from", "lookup", "--wait", "--timeout", "3m")
        c.expect(cell, code == 0, f"ajs retry --from lookup --wait exited {code}")
        if retried:
            check_retried_from_lookup(c, cell, failed_id, run_from_status(retried))


# ---- MCP ----------------------------------------------------------------------


class MCP:
    def __init__(self, client: MCPClient) -> None:
        self.c = client

    def get(self, run_id: str) -> Run:
        out = self.c.call("get_run", {"run_id": run_id})
        return Run(
            run_view(out["run"]),
            task_rows(out.get("task_runs", [])),
            usage(out.get("usage")),
            out.get("approvals", []),
        )

    def start(self, job: str, inputs: Mapping[str, Any]) -> str:
        return str(
            self.c.call("start_run", {"job_name": job, "inputs": dict(inputs)})["run"]["run_id"]
        )

    def wait(self, run_id: str) -> Run:
        def done() -> Run | None:
            run = self.get(run_id)
            return run if run.view.status in TERMINAL else None

        return wait_until(f"run {run_id}", done, RUN_TIMEOUT)

    def wait_waiting(self, run_id: str) -> None:
        def waiting() -> bool | None:
            run = self.get(run_id)
            return True if any(a.get("status") == "waiting" for a in run.approvals) else None

        wait_until(f"approval of {run_id}", waiting, RUN_TIMEOUT)


def mcp_list_jobs(c: Checks, mcp: MCP) -> None:
    jobs = {j["name"] for j in mcp.c.call("list_jobs", {"page_size": 500})["jobs"]}
    for job in JOBS:
        c.expect(f"{job}/mcp", job in jobs, "list_jobs lists the job")


def mcp_research(c: Checks, mcp: MCP) -> None:
    cell = "research/mcp"
    desc = mcp.c.call("describe_job", {"job_name": "research"})
    deps = {t["task_id"]: t["depends_on"] for t in desc["tasks"]}
    c.expect(
        cell,
        set(deps) == {"note", "summary", "report"} and "note" in deps["summary"],
        f"describe_job shows the graph ({deps})",
    )
    topic = "synthetic glaciers"
    run = mcp.wait(mcp.start("research", {"topic": topic, "sources": SOURCES}))
    c.expect(cell, run.view.trigger == "agent", f"trigger is agent ({run.view.trigger})")
    check_research(c, cell, run, topic)
    lines = mcp.c.call("get_task_logs", {"run_id": run.view.run_id, "task_id": "note[0]"})["lines"]
    c.expect(
        cell,
        any(x["message"] == "reading source 0" for x in lines),
        "get_task_logs of note[0]",
    )


def mcp_approval(c: Checks, mcp: MCP) -> None:
    cell = "approval_pipeline/mcp"
    run_id = mcp.start("approval_pipeline", {"title": "MCP notes"})
    mcp.wait_waiting(run_id)
    mcp.c.call(
        "approve",
        {"run_id": run_id, "task_id": "review", "comment": "synthetic: agent ok"},
    )
    check_approved(c, cell, mcp.wait(run_id), "MCP notes", "synthetic: agent ok")
    run_id = mcp.start("approval_pipeline", {"title": "MCP again"})
    mcp.wait_waiting(run_id)
    mcp.c.call(
        "reject",
        {"run_id": run_id, "task_id": "review", "reason": "synthetic: agent says no"},
    )
    check_rejected(c, cell, mcp.wait(run_id), "synthetic: agent says no")


def mcp_digest(c: Checks, mcp: MCP) -> None:
    check_digest(c, "digest/mcp", mcp.wait(mcp.start("digest", {})), "agent")


def mcp_flaky(c: Checks, mcp: MCP, tool: str) -> None:
    cell = "flaky_tool/mcp"
    sku = "SKU-MCP-1"
    check_flaky_ok(c, cell, mcp.wait(mcp.start("flaky_tool", flaky_inputs(sku, 2, "flaky"))), sku)
    broken = mcp.wait(mcp.start("flaky_tool", flaky_inputs("SKU-MCP-BROKEN", 0, "broken")))
    c.expect(
        cell,
        broken.view.status == "failed",
        f"broken run failed ({broken.view.status})",
    )
    check_explanation(c, cell, mcp.c.call("explain_failure", {"run_id": broken.view.run_id}))

    http_json(f"{tool}/heal", {"sku": "SKU-MCP-BROKEN"})
    out = mcp.c.call("retry_run", {"run_id": broken.view.run_id, "from_task_id": "lookup"})
    trigger = out["run"].get("trigger")
    c.expect(cell, trigger == "agent", f"retry_run trigger is agent ({trigger})")
    check_retried_from_lookup(c, cell, broken.view.run_id, mcp.wait(str(out["run"]["run_id"])))


# ---- a webhook: a research run started by a sender with the secret ----------


def webhook_cells(c: Checks, api: API, cli: CLI, mcp: MCP, base: str, namespace: str) -> None:
    cell = "webhook/api"
    created = api.c.call("ajs.v1.WebhookService/CreateWebhook", {"jobName": "research"})
    hook, secret = created["webhook"], str(created.get("secret") or "")
    path = str(hook.get("path") or "")
    c.expect(
        cell,
        path == f"/webhooks/v1/{namespace}/{hook.get('id')}",
        f"the path names the namespace and the webhook ({path})",
    )
    c.expect(cell, secret.startswith("ajsw_"), "the secret is shown once, on creation")
    url = base.rstrip("/") + path
    topic = "synthetic currents"
    inputs = {"topic": topic, "sources": SOURCES}

    status, _ = post_json(url, inputs, {"Ajs-Webhook-Secret": "ajsw_not-the-secret"})
    c.expect(cell, status == 401, f"a wrong secret is refused with 401 ({status})")
    status, _ = post_json(url, inputs)
    c.expect(cell, status == 401, f"no secret is refused with 401 ({status})")
    status, out = post_json(url, {"sources": SOURCES}, {"Ajs-Webhook-Secret": secret})
    c.expect(
        cell,
        status == 400 and out.get("code") == "invalid_argument",
        f"inputs without a topic are refused with 400 invalid_argument ({status} {out})",
    )

    status, out = post_json(url, inputs, {"Ajs-Webhook-Secret": secret})
    run_id = str(out.get("runId") or "")
    if not c.expect(cell, status == 200 and bool(run_id), f"the secret starts a run ({status})"):
        return
    run = api.wait(run_id)
    c.expect(cell, run.view.trigger == "webhook", f"trigger is webhook ({run.view.trigger})")
    check_research(c, cell, run, topic)

    got = api.c.call("ajs.v1.WebhookService/GetWebhook", {"jobName": "research"})["webhook"]
    c.expect(cell, "secret" not in got, "GetWebhook does not show the secret")
    c.expect(cell, bool(got.get("lastUsedAt")), "GetWebhook shows when it was last used")

    trigger = cli.status(run_id).view.trigger
    c.expect("webhook/cli", trigger == "webhook", f"ajs status shows trigger webhook ({trigger})")
    trigger = mcp.get(run_id).view.trigger
    c.expect("webhook/mcp", trigger == "webhook", f"get_run shows trigger webhook ({trigger})")

    api.c.call("ajs.v1.WebhookService/DeleteWebhook", {"jobName": "research"})
    status, _ = post_json(url, inputs, {"Ajs-Webhook-Secret": secret})
    c.expect(cell, status == 401, f"a deleted webhook is refused with 401 ({status})")


# ---- event waits: a run waits for the month-end close, a webhook delivers it --

CLOSE_EVENT = "month_end_close"


def event_wait(api: API, run_id: str) -> dict[str, Any]:
    """The run's event wait step (the example has exactly one)."""
    waits = api.c.call("ajs.v1.RunService/GetRun", {"runId": run_id}).get("eventWaits", [])
    return dict(waits[0]) if waits else {}


def wait_event_waiting(api: API, run_id: str) -> dict[str, Any]:
    def waiting() -> dict[str, Any] | None:
        wait = event_wait(api, run_id)
        if short(wait.get("status")) == "waiting":
            return wait
        run = api.get(run_id)
        if run.view.status in TERMINAL:
            raise RuntimeError(f"run {run_id} ended before its event wait: {run.view.status}")
        return None

    return wait_until(f"event wait of {run_id}", waiting, RUN_TIMEOUT)


def check_reports(c: Checks, cell: str, run: Run, period: str) -> None:
    c.expect(cell, run.view.status == "succeeded", f"the run succeeded ({run.view.status})")
    reports = run.last("build_reports")
    c.expect(
        cell,
        reports is not None
        and reports.status == "succeeded"
        and reports.outputs == {"report": f"Client reports for {period}"},
        f"build_reports received the event body ({reports})",
    )
    close = run.last(CLOSE_EVENT)
    c.expect(
        cell,
        close is not None
        and close.status == "succeeded"
        and isinstance(close.outputs.get("body"), dict)
        and close.outputs["body"] == {"period": period}
        and bool(close.outputs.get("event_id"))
        and bool(close.outputs.get("received_at")),
        f"the event step has event_id, received_at and the body ({close})",
    )


def event_cells(
    c: Checks, api: API, cli: CLI, mcp: MCP, base: str, namespace: str, spec_dir: Path
) -> None:
    cell = "events/api"
    # The schedule of client_reports names calendar br, so it must exist to deploy.
    api.c.call("ajs.v1.CalendarService/CreateCalendar", {"name": "br"})
    api.deploy("client_reports", spec_dir / "client_reports.json")
    period = "2026-11"

    run_id = api.start("client_reports", {})
    wait = wait_event_waiting(api, run_id)
    c.expect(cell, wait.get("name") == CLOSE_EVENT, f"the run waits for {CLOSE_EVENT} ({wait})")
    c.expect(cell, bool(wait.get("deadline")), "the wait shows its deadline")

    created = api.c.call(
        "ajs.v1.WebhookService/CreateEventWebhook",
        {"jobName": "client_reports", "eventName": CLOSE_EVENT},
    )
    hook, secret = created["webhook"], str(created.get("secret") or "")
    path = str(hook.get("path") or "")
    c.expect(
        cell,
        path == f"/webhooks/v1/{namespace}/events/{hook.get('id')}",
        f"the event webhook path names the namespace and the webhook ({path})",
    )
    url = base.rstrip("/") + path
    status, _ = post_json(url, {"period": period}, {"Ajs-Webhook-Secret": "ajsw_not-the-secret"})
    c.expect(cell, status == 401, f"a wrong secret is refused with 401 ({status})")
    status, out = post_json(url, {"period": period}, {"Ajs-Webhook-Secret": secret})
    c.expect(cell, status == 200, f"the secret delivers the event ({status} {out})")
    c.expect(
        cell,
        run_id in out.get("deliveredTo", []),
        f"deliveredTo holds the waiting run ({out})",
    )
    event_id = str(out.get("eventId") or "")

    run = api.wait(run_id)
    check_reports(c, cell, run, period)
    received = event_wait(api, run_id)
    c.expect(
        cell,
        short(received.get("status")) == "received" and received.get("eventId") == event_id,
        f"the wait is received with the event's ID ({received})",
    )

    # The event is stored now, so a run that starts later takes it at once.
    second = api.start("client_reports", {})
    run2 = api.wait(second)
    check_reports(c, "events/accept_since", run2, period)
    again = event_wait(api, second)
    c.expect(
        "events/accept_since",
        short(again.get("status")) == "received" and again.get("eventId") == event_id,
        f"the stored event answered the wait ({again})",
    )

    # No run waits now: ajs says the event is stored for later waits.
    proc = subprocess.run(
        [
            cli.ajs,
            "event",
            "send",
            "client_reports",
            CLOSE_EVENT,
            "--body",
            '{"period": "2026-12"}',
        ],
        cwd=cli.repo,
        env=cli.env,
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    c.expect(
        "events/cli",
        proc.returncode == 0 and "no run is waiting for it" in proc.stdout,
        f"ajs event send with no waiting run says so ({proc.returncode} {proc.stdout!r} "
        f"{proc.stderr!r})",
    )

    api.c.call(
        "ajs.v1.WebhookService/DeleteEventWebhook",
        {"jobName": "client_reports", "eventName": CLOSE_EVENT},
    )
    status, _ = post_json(url, {"period": period}, {"Ajs-Webhook-Secret": secret})
    c.expect(cell, status == 401, f"a deleted event webhook is refused with 401 ({status})")


# ---- the schedule: a real scheduled run, read through every interface --------


def trigger_command(temporal: str, schedule_id: str) -> list[str]:
    """The Temporal CLI call that starts a run of the schedule now.

    AllowAll, so a run the cron started at the same moment cannot make
    Temporal skip this one.
    """
    return [
        *shlex.split(temporal),
        "schedule",
        "trigger",
        "--schedule-id",
        schedule_id,
        "--overlap-policy",
        "AllowAll",
    ]


def trigger_schedule(temporal: str, schedule_id: str) -> None:
    proc = subprocess.run(
        trigger_command(temporal, schedule_id),
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"temporal schedule trigger exited {proc.returncode}: {proc.stderr}")


def scheduled_cells(c: Checks, api: API, cli: CLI, mcp: MCP, temporal: str) -> None:
    # Trigger the schedule rather than wait up to a minute for its cron tick.
    # The run still goes through the Temporal Schedule the deploy made, so it
    # is recorded by its own workflow with trigger schedule, as a cron run is.
    sched = api.c.call("ajs.v1.ScheduleService/GetSchedule", {"jobName": "digest"})["schedule"]
    schedule_id = str(sched.get("temporalScheduleId") or "")
    if not c.expect("digest/api", bool(schedule_id), "the schedule names its Temporal schedule"):
        return
    seen = {str(r["id"]) for r in api.scheduled_runs()}
    trigger_schedule(temporal, schedule_id)

    def succeeded_run() -> str | None:
        for r in api.scheduled_runs():
            if str(r["id"]) not in seen and short(r.get("status")) == "succeeded":
                return str(r["id"])
        return None

    try:
        run_id = wait_until("a scheduled digest run", succeeded_run, RUN_TIMEOUT, interval=2)
    except TimeoutError as exc:
        c.expect(
            "digest/api",
            False,
            f"{exc}; schedule-triggered runs seen: {api.scheduled_runs()}",
        )
        print(f"schedule: {sched}", file=sys.stderr)
        return
    check_digest(c, "digest/api", api.get(run_id), "schedule")

    code, out = cli.run("runs", "--job", "digest")
    listed = [r for r in (out or {}).get("runs", []) if r.get("run_id") == run_id]
    c.expect(
        "digest/cli",
        code == 0 and bool(listed) and listed[0].get("trigger") == "schedule",
        "ajs runs lists the scheduled run",
    )
    check_digest(c, "digest/cli", cli.status(run_id), "schedule")

    runs = mcp.c.call("list_runs", {"job_name": "digest"})["runs"]
    listed = [r for r in runs if r["run_id"] == run_id]
    c.expect(
        "digest/mcp",
        bool(listed) and listed[0].get("trigger") == "schedule",
        "list_runs lists the scheduled run",
    )
    check_digest(c, "digest/mcp", mcp.get(run_id), "schedule")


# ---- late runs: a run past its job's late_after is flagged, then stays so ----


def spec_version(python: str, document: Mapping[str, Any]) -> str:
    """The version of a spec document, from the SDK (run through --python)."""
    code = (
        "import json, sys; from ajs.spec import compute_version; "
        "print(compute_version(json.load(sys.stdin)))"
    )
    proc = subprocess.run(
        [*shlex.split(python), "-c", code],
        input=json.dumps(document),
        capture_output=True,
        text=True,
        timeout=120,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"compute_version exited {proc.returncode}: {proc.stderr}")
    return proc.stdout.strip()


def seconds(duration: Any) -> float:
    """A protojson Duration such as "4.2s", in seconds."""
    return float(str(duration).removesuffix("s"))


def late_cells(c: Checks, api: API, cli: CLI, mcp: MCP, python: str, spec_dir: Path) -> str:
    """Run the late cells; return the ID of the run that was flagged late."""
    cell = "late/api"
    original = spec_dir / "catalogue.json"
    spec = json.loads(original.read_text())
    # The calendar br exists since event_cells; a run is late after two seconds here.
    spec["lateAfter"] = "2s"
    spec["version"] = spec_version(python, spec)
    short_spec = spec_dir / "catalogue-late-2s.json"
    short_spec.write_text(json.dumps(spec))
    api.deploy("catalogue", short_spec)

    run_id = api.start("catalogue", {"delay_seconds": 6})

    def flagged() -> dict[str, Any] | None:
        run = api.c.call("ajs.v1.RunService/GetRun", {"runId": run_id})["run"]
        if run.get("lateAt"):
            return run
        if short(run.get("status")) in TERMINAL:
            raise RuntimeError(f"run {run_id} ended before it was flagged late: {run}")
        return None

    running = wait_until(f"run {run_id} to be late", flagged, RUN_TIMEOUT, interval=0.5)
    c.expect(
        cell,
        short(running.get("status")) == "running",
        f"GetRun has lateAt while the run runs ({running.get('status')})",
    )

    code, out = cli.run("runs", "--late", "--job", "catalogue")
    listed = [r for r in (out or {}).get("runs", []) if r.get("run_id") == run_id]
    c.expect("late/cli", code == 0 and bool(listed), "ajs runs --late lists the late run")
    got = mcp.c.call("get_run", {"run_id": run_id})
    c.expect(
        "late/mcp",
        got["run"].get("late") is True,
        f"get_run says the run is late ({got['run'].get('late')})",
    )

    api.wait(run_id)
    done = api.c.call("ajs.v1.RunService/GetRun", {"runId": run_id})["run"]
    c.expect(cell, short(done.get("status")) == "succeeded", f"the late run succeeded ({done})")
    late_by = seconds(done.get("lateBy", "0s"))
    c.expect(cell, late_by >= 4, f"lateBy is at least 4s ({done.get('lateBy')})")
    time.sleep(2)
    again = api.c.call("ajs.v1.RunService/GetRun", {"runId": run_id})["run"]
    c.expect(
        cell,
        again.get("lateBy") == done.get("lateBy") and again.get("lateAt") == done.get("lateAt"),
        f"lateBy stays the same once the run ended ({done.get('lateBy')}, {again.get('lateBy')})",
    )

    # Back to the example's own spec: the last version has late_after 2h.
    version = api.deploy("catalogue", original)
    got = api.c.call(
        "ajs.v1.JobService/GetJobVersion", {"jobName": "catalogue", "version": version}
    )
    c.expect(
        cell,
        got["version"]["spec"].get("lateAfter") == "7200s",
        f"the last version has late_after 2h ({got['version']['spec'].get('lateAfter')})",
    )

    # On time: under the 2h version, so a slow stack cannot make it late.
    on_time = api.wait(api.start("catalogue", {"delay_seconds": 0}))
    run = api.c.call("ajs.v1.RunService/GetRun", {"runId": on_time.view.run_id})["run"]
    c.expect(
        cell,
        on_time.view.status == "succeeded" and not run.get("lateAt"),
        f"a run that ends in time succeeds with no lateAt ({run})",
    )
    return run_id


# ---- slack alerts: a fake Slack receives them (deploy/fake_slack.py) --------

SLACK_PATH = "/services/T0000/B0000/E2E0000"
SLACK_URL = f"https://hooks.slack.com{SLACK_PATH}"
SLACK_WAIT = 60.0


def slack_messages(slack: str) -> list[dict[str, Any]]:
    out = http_json(f"{slack}/messages")["messages"]
    assert isinstance(out, list)
    return out


def slack_texts(slack: str) -> list[tuple[str, str]]:
    """(path, text) of every message the fake Slack has received."""
    return [(m["path"], str(m["body"].get("text", ""))) for m in slack_messages(slack)]


def slack_cells(
    c: Checks,
    api: API,
    cli: CLI,
    mcp: MCP,
    python: str,
    spec_dir: Path,
    slack: str,
    namespace: str,
) -> None:
    """Set the webhook, send a test alert, run the late cells and wait for the
    late alert. The webhook is deleted at the end, so later cells send nothing."""
    cell = "slack"
    # The job filter names a deployed job.
    api.deploy("catalogue", spec_dir / "catalogue.json")
    api.c.call(
        "ajs.v1.NotificationService/SetSlackWebhook",
        {"url": SLACK_URL, "events": ["run_late", "run_failed"], "jobs": ["catalogue"]},
    )
    try:
        settings = api.c.call("ajs.v1.NotificationService/GetNotificationSettings", {})
        c.expect(
            cell,
            "/services/" not in json.dumps(settings)
            and settings["settings"].get("slackHost") == "hooks.slack.com",
            f"GetNotificationSettings has the host and no URL path ({settings})",
        )
        proc = subprocess.run(
            [cli.ajs, "notifications", "show"],
            cwd=cli.repo,
            env=cli.env,
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
        c.expect(
            "slack/cli",
            proc.returncode == 0 and "Slack: set (hooks.slack.com)" in proc.stdout,
            f"ajs notifications show prints the host ({proc.stdout.strip()!r})",
        )
        api.c.call("ajs.v1.NotificationService/SendTestNotification", {})
        want = f"Test alert from ajs: Slack alerts for namespace {namespace} are set up."
        c.expect(
            cell,
            (SLACK_PATH, want) in slack_texts(slack),
            "the test alert reached the fake Slack at the webhook path",
        )

        run_id = late_cells(c, api, cli, mcp, python, spec_dir)

        def alert() -> str | None:
            for _, text in slack_texts(slack):
                if text.startswith("Run late: catalogue") and f"Run {run_id}." in text:
                    return text
            return None

        try:
            text = wait_until(f"the late alert of run {run_id}", alert, SLACK_WAIT, interval=1.0)
        except Exception:
            print(f"fake Slack received: {json.dumps(slack_messages(slack))}", file=sys.stderr)
            raise
        c.expect(
            cell,
            text.endswith("|Open run>") and f" <http://localhost:3000/runs/{run_id}|" in text,
            f"the late alert links to the run ({text})",
        )
    finally:
        api.c.call("ajs.v1.NotificationService/DeleteSlackWebhook", {})


def cell(c: Checks, name: str, fn: Callable[[], None]) -> None:
    """Run one group of cells; an exception fails it without stopping the rest."""
    try:
        fn()
    except Exception as exc:
        c.expect(name, False, f"stopped: {type(exc).__name__}: {exc}")


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    for flag in (
        "--api",
        "--mcp",
        "--tool",
        "--ajs",
        "--python",
        "--spec-dir",
        "--repo",
        "--namespace",
        "--temporal",
        "--slack",
    ):
        p.add_argument(flag, required=True)
    args = p.parse_args()
    token = os.environ.get("AJS_E2E_TOKEN", "")
    if not token:
        print("AJS_E2E_TOKEN is not set", file=sys.stderr)
        return 2
    c = Checks()
    api = API(APIClient(args.api, token))
    spec_dir = Path(args.spec_dir)
    versions = {job: api.deploy(job, spec_dir / f"{job}.json") for job in JOBS}
    mcp_client = MCPClient(args.mcp, token)
    mcp_client.initialize()
    mcp = MCP(mcp_client)
    cli = CLI(args.ajs, args.python, Path(args.repo), args.api, token)

    tool = args.tool.rstrip("/")
    groups: list[tuple[str, Callable[[], None]]] = [
        ("research/api", lambda: api_research(c, api)),
        ("approval_pipeline/api", lambda: api_approval(c, api)),
        ("digest/api", lambda: api_digest(c, api)),
        ("flaky_tool/api", lambda: api_flaky(c, api, tool)),
    ]
    for job in JOBS:
        groups.append((f"{job}/cli", functools.partial(cli_deploy, c, cli, job, versions[job])))
    groups += [
        ("research/cli", lambda: cli_research(c, cli)),
        ("approval_pipeline/cli", lambda: cli_approval(c, cli)),
        ("digest/cli", lambda: cli_digest(c, cli)),
        ("flaky_tool/cli", lambda: cli_flaky(c, cli, tool)),
        ("mcp", lambda: mcp_list_jobs(c, mcp)),
        ("research/mcp", lambda: mcp_research(c, mcp)),
        ("approval_pipeline/mcp", lambda: mcp_approval(c, mcp)),
        ("digest/mcp", lambda: mcp_digest(c, mcp)),
        ("flaky_tool/mcp", lambda: mcp_flaky(c, mcp, tool)),
        ("webhook", lambda: webhook_cells(c, api, cli, mcp, args.api, args.namespace)),
        (
            "events",
            lambda: event_cells(c, api, cli, mcp, args.api, args.namespace, spec_dir),
        ),
        (
            "slack",
            lambda: slack_cells(
                c,
                api,
                cli,
                mcp,
                args.python,
                spec_dir,
                args.slack.rstrip("/"),
                args.namespace,
            ),
        ),
        ("digest/schedule", lambda: scheduled_cells(c, api, cli, mcp, args.temporal)),
    ]
    for name, fn in groups:
        cell(c, name, fn)

    if c.failures:
        print(
            f"{len(c.failures)} of {len(c.failures) + c.passed} example check(s) failed:",
            file=sys.stderr,
        )
        for f in c.failures:
            print(f"  {f}", file=sys.stderr)
        return 1
    print(f"all {c.passed} example checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
