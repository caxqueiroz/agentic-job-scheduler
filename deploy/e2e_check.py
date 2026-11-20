"""End-to-end checks against a running stack (see `bash deploy/smoke.sh e2e`).

Usage: AJS_E2E_TOKEN=<admin token> python3 -I deploy/e2e_check.py <api url> <spec dir>

<spec dir> holds e2e_ok.json and e2e_fail.json (from `ajs spec`). The
script deploys both jobs of sdk/python/examples/e2e.py, starts a run of
each through the API and checks that:

- e2e_ok succeeds, with the expected outputs in the run index and the logs
  of every task (each fan-out item separately);
- e2e_fail fails after two attempts of its task, with the task's error in
  the run and in both attempts.

Standard library only. Synthetic data only.
"""

from __future__ import annotations

import json
import os
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

TERMINAL = {"RUN_STATUS_SUCCEEDED", "RUN_STATUS_FAILED", "RUN_STATUS_CANCELLED"}
TIMEOUT_S = 180


class Check:
    def __init__(self, api: str, token: str) -> None:
        self.api = api.rstrip("/")
        self.token = token
        self.failures: list[str] = []

    def call(self, procedure: str, body: dict[str, Any]) -> dict[str, Any]:
        req = urllib.request.Request(
            f"{self.api}/{procedure}",
            data=json.dumps(body).encode(),
            method="POST",
            headers={"Content-Type": "application/json", "Authorization": f"Bearer {self.token}"},
        )
        try:
            with urllib.request.urlopen(req, timeout=10) as resp:
                out: dict[str, Any] = json.loads(resp.read() or b"{}")
                return out
        except urllib.error.HTTPError as exc:
            raise SystemExit(f"{procedure}: HTTP {exc.code}: {exc.read().decode()}") from None

    def expect(self, ok: bool, what: str) -> None:
        print(("ok   " if ok else "FAIL ") + what)
        if not ok:
            self.failures.append(what)

    def deploy(self, job: str, spec_file: Path) -> None:
        spec = json.loads(spec_file.read_text())
        out = self.call(
            "ajs.v1.JobService/DeployJobVersion",
            {"jobName": job, "spec": spec, "codeRef": "local/python-worker:e2e"},
        )
        print(f"deployed {job} version {out['version']['version']}")

    def run(self, job: str, inputs: dict[str, Any]) -> tuple[dict[str, Any], list[dict[str, Any]]]:
        run = self.call("ajs.v1.RunService/StartRun", {"jobName": job, "inputs": inputs})["run"]
        print(f"started {job} run {run['id']}")
        deadline = time.monotonic() + TIMEOUT_S
        while time.monotonic() < deadline:
            got = self.call("ajs.v1.RunService/GetRun", {"runId": run["id"]})
            if got["run"]["status"] in TERMINAL:
                return got["run"], got.get("taskRuns", [])
            time.sleep(1)
        raise SystemExit(f"run {run['id']} of {job} did not finish in {TIMEOUT_S}s")

    def logs(self, run_id: str) -> list[dict[str, Any]]:
        out: list[dict[str, Any]] = []
        token = ""
        while True:
            page = self.call(
                "ajs.v1.RunService/ListTaskLogs",
                {"runId": run_id, "pageSize": 500, "pageToken": token},
            )
            out.extend(page.get("logs", []))
            token = page.get("nextPageToken", "")
            if not token:
                return out


def by_task(task_runs: list[dict[str, Any]]) -> dict[str, list[dict[str, Any]]]:
    out: dict[str, list[dict[str, Any]]] = {}
    for t in task_runs:
        out.setdefault(t["taskId"], []).append(t)
    for attempts in out.values():
        attempts.sort(key=lambda t: t.get("attempt", 1))
    return out


def check_ok(c: Check) -> None:
    run, task_runs = c.run("e2e_ok", {"text": "alpha be gamma"})
    c.expect(run["status"] == "RUN_STATUS_SUCCEEDED", f"e2e_ok succeeded ({run['status']})")
    tasks = by_task(task_runs)
    want = {
        "split": {"words": ["alpha", "be", "gamma"]},
        "measure[0]": {"length": 5},
        "measure[1]": {"length": 2},
        "measure[2]": {"length": 5},
        "total": {"total": 12, "key": f"{run['id']}:total:report"},
    }
    for task, outputs in want.items():
        attempts = tasks.get(task, [])
        last = attempts[-1] if attempts else {}
        c.expect(
            last.get("status") == "TASK_RUN_STATUS_SUCCEEDED" and last.get("outputs") == outputs,
            f"e2e_ok {task} succeeded with outputs {outputs} (got {last.get('outputs')})",
        )
    lines = c.logs(run["id"])
    messages = {(line["taskRowId"], line["line"]["message"]) for line in lines}
    for row, msg in [
        ("split", "splitting 14 characters"),
        ("measure[0]", "measuring item 0"),
        ("measure[1]", "measuring item 1"),
        ("measure[2]", "measuring item 2"),
        ("total", "adding 3 lengths"),
    ]:
        c.expect((row, msg) in messages, f"e2e_ok log of {row}: {msg!r}")


def check_fail(c: Check) -> None:
    run, task_runs = c.run("e2e_fail", {"order": "order-0001"})
    reason = "SyntheticServiceError: synthetic service unavailable for order order-0001"
    c.expect(run["status"] == "RUN_STATUS_FAILED", f"e2e_fail failed ({run['status']})")
    c.expect(
        reason in run.get("error", ""),
        f"e2e_fail run error names the cause ({run.get('error')!r})",
    )
    attempts = by_task(task_runs).get("always_fails", [])
    c.expect(
        [a.get("attempt", 1) for a in attempts] == [1, 2],
        f"always_fails was tried twice (attempts {[a.get('attempt', 1) for a in attempts]})",
    )
    for a in attempts:
        c.expect(
            a.get("status") == "TASK_RUN_STATUS_FAILED" and reason in a.get("error", ""),
            f"always_fails attempt {a.get('attempt', 1)} failed with the cause in the index",
        )
    warned = {
        line.get("attempt", 1)
        for line in c.logs(run["id"])
        if line["line"]["message"].startswith("attempt ")
    }
    c.expect(warned == {1, 2}, f"always_fails logged on both attempts ({sorted(warned)})")


def main() -> int:
    api, spec_dir = sys.argv[1], Path(sys.argv[2])
    token = os.environ.get("AJS_E2E_TOKEN", "")
    if not token:
        print("AJS_E2E_TOKEN is not set", file=sys.stderr)
        return 2
    c = Check(api, token)
    for job in ("e2e_ok", "e2e_fail"):
        c.deploy(job, spec_dir / f"{job}.json")
    check_ok(c)
    check_fail(c)
    if c.failures:
        print(f"{len(c.failures)} end-to-end check(s) failed", file=sys.stderr)
        return 1
    print("end-to-end checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
