"""Write the job spec fixtures the Go tests decode (testdata/jobspec/).

Run from sdk/python:  uv run python tests/gen_fixtures.py
test_fixtures.py fails when the committed files are out of date.
"""

from __future__ import annotations

import copy
import importlib
import json
import sys
from pathlib import Path
from typing import Any

SDK = Path(__file__).resolve().parents[1]
REPO = SDK.parents[1]
FIXTURES = REPO / "testdata" / "jobspec"

for path in (SDK / "src", SDK / "examples", SDK / "tests" / "jobs"):
    if str(path) not in sys.path:
        sys.path.insert(0, str(path))

import ajs  # noqa: E402

#: Fixture file stem -> module that defines the job.
JOB_MODULES = {
    "linear": "linear",
    "fan_out_in": "fan_out_in",
    "conditional": "conditional",
    "approval": "approval",
    "event_wait": "event_wait",
    "edge_numbers": "edge_numbers",
    "business_day": "business_day",
    "late_run": "late_run",
}


KIND_NUMBERS = {
    "TASK_KIND_PYTHON": 1,
    "TASK_KIND_LLM": 2,
    "TASK_KIND_TOOL": 3,
    "TASK_KIND_APPROVAL": 4,
    "TASK_KIND_EVENT": 5,
}


def with_explicit_defaults(spec: dict[str, Any]) -> dict[str, Any]:
    """Return ``spec`` spelled differently but meaning the same thing.

    Default-valued fields are spelled out, some field names use their proto
    names, enums use numbers and durations a shorter form. protojson accepts
    all of these, so Go and Python must give this spec the same version.
    """
    out = copy.deepcopy(spec)
    out["spec_format"] = out.pop("specFormat")
    out.setdefault("description", "")
    out.setdefault("edges", [])
    for task in out["tasks"]:
        task.setdefault("config", None)
        task["kind"] = KIND_NUMBERS[task["kind"]]
        task.setdefault("inputs", {})
        retry = task.get("retry")
        if isinstance(retry, dict):
            retry.setdefault("maximumAttempts", 0)
            retry.setdefault("backoffCoefficient", 0)
            retry.setdefault("nonRetryableErrors", [])
            if retry.get("initialInterval") == "1.500s":
                retry["initial_interval"] = "1.5s"
                del retry["initialInterval"]
        idempotency = task.get("idempotency")
        if isinstance(idempotency, dict):
            idempotency.setdefault("key", "")
    return out


def fixtures() -> dict[str, str]:
    """Return fixture file name -> content."""
    files: dict[str, str] = {}
    for stem, module_name in JOB_MODULES.items():
        spec = ajs.build(importlib.import_module(module_name))
        files[f"{stem}.json"] = spec.to_json(indent=2)
        if stem == "linear":
            explicit = with_explicit_defaults(spec.to_dict())
            files["explicit_defaults.json"] = (
                json.dumps(explicit, indent=2, sort_keys=True, ensure_ascii=False) + "\n"
            )
    return files


def main() -> int:
    FIXTURES.mkdir(parents=True, exist_ok=True)
    for name, content in fixtures().items():
        (FIXTURES / name).write_text(content, encoding="utf-8")
        print(f"wrote {FIXTURES / name}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
