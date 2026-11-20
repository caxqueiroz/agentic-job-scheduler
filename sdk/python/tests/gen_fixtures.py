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
    "edge_numbers": "edge_numbers",
}


def with_explicit_defaults(spec: dict[str, Any]) -> dict[str, Any]:
    """Return ``spec`` with default-valued fields spelled out.

    proto3 JSON leaves defaults out, so the Go decoder must treat both forms
    as the same spec with the same version.
    """
    out = copy.deepcopy(spec)
    out.setdefault("description", "")
    for task in out["tasks"]:
        task.setdefault("config", None)
        retry = task.get("retry")
        if isinstance(retry, dict):
            retry.setdefault("maximumAttempts", 0)
            retry.setdefault("backoffCoefficient", 0)
            retry.setdefault("nonRetryableErrors", [])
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
