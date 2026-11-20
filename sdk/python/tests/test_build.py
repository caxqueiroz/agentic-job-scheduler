"""Building is deterministic and pure; the example jobs build as expected."""

from __future__ import annotations

import builtins
import importlib
import os
import socket
import subprocess
import sys
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

import ajs
from ajs.definition import current_definition

SDK = Path(__file__).resolve().parents[1]
EXAMPLES = ("linear", "fan_out_in", "conditional", "approval")


def _explode(**kwargs: object) -> None:
    raise AssertionError("task functions must not run while a spec is built")


boom = ajs.task(id="boom", outputs=["value"])(_explode)
after = ajs.task(id="after")(_explode)


def build(body: Callable[[], object], name: str = "test", **settings: Any) -> ajs.JobSpec:
    return ajs.spec_from_job(ajs.Job(body, name=name, **settings))


def example(name: str) -> Any:
    return importlib.import_module(name)


# ---- determinism ---------------------------------------------------------------


@pytest.mark.parametrize("name", EXAMPLES)
def test_building_twice_gives_identical_bytes(name: str) -> None:
    first = ajs.build(example(name))
    second = ajs.build(example(name))
    assert first.to_json() == second.to_json()
    assert first.version == second.version
    assert first.version.startswith("sha256:") and len(first.version) == 71


def test_a_fresh_interpreter_gives_the_same_versions() -> None:
    script = (
        "import importlib, ajs\n"
        f"for name in {EXAMPLES!r}:\n"
        "    print(ajs.build(importlib.import_module(name)).version)\n"
    )
    env = dict(os.environ)
    env["PYTHONPATH"] = os.pathsep.join(str(SDK / p) for p in ("src", "examples"))
    expected = [ajs.build(example(name)).version for name in EXAMPLES]
    for seed in ("0", "12345"):
        env["PYTHONHASHSEED"] = seed
        result = subprocess.run(
            [sys.executable, "-c", script], env=env, capture_output=True, text=True, check=True
        )
        assert result.stdout.split() == expected


def test_declaration_order_of_independent_tasks_does_not_matter() -> None:
    one = ajs.task(id="one")(_explode)
    two = ajs.task(id="two")(_explode)
    first = build(lambda: (one(), two()))
    second = build(lambda: (two(), one()))
    assert first.version == second.version


def test_any_change_changes_the_version() -> None:
    def variant(**settings: Any) -> str:
        task_settings = settings.pop("task", {})
        t = ajs.task(id="t", **task_settings)(_explode)
        return build(lambda: t(), **settings).version

    versions = [
        variant(),
        variant(description="other"),
        variant(schedule="0 6 * * *"),
        variant(schedule=ajs.Schedule("0 6 * * *", timezone="Europe/Lisbon")),
        variant(task={"retries": 1}),
        variant(task={"retries": 2}),
        variant(task={"start_to_close": 10}),
        variant(task={"outputs": ["x"]}),
        variant(task={"idempotency": "not_idempotent"}),
        variant(task={"kind": "llm"}),
        variant(name="renamed"),
        variant(task={"optional": True}),
        variant(run_timeout=60),
    ]
    assert len(set(versions)) == len(versions)


def test_version_ignores_the_version_field() -> None:
    spec = ajs.build(example("linear"))
    assert ajs.compute_version(spec.to_dict()) == spec.version


# ---- purity --------------------------------------------------------------------


def test_task_functions_never_run_during_build() -> None:
    spec = build(lambda: boom() >> after(value=1))
    assert spec.task_ids == ["after", "boom"]


def test_build_opens_no_network_connections(monkeypatch: pytest.MonkeyPatch) -> None:
    def refuse(*args: object, **kwargs: object) -> None:
        raise AssertionError("building a spec must not use the network")

    monkeypatch.setattr(socket, "socket", refuse)
    monkeypatch.setattr(socket, "create_connection", refuse)
    for name in EXAMPLES:
        ajs.build(example(name))


def test_build_writes_no_files(monkeypatch: pytest.MonkeyPatch) -> None:
    real_open = builtins.open

    def read_only_open(file: Any, mode: str = "r", *args: Any, **kwargs: Any) -> Any:
        if any(flag in mode for flag in "wax+"):
            raise AssertionError(f"building a spec must not write files ({file!r})")
        return real_open(file, mode, *args, **kwargs)

    monkeypatch.setattr(builtins, "open", read_only_open)
    for name in EXAMPLES:
        ajs.build(example(name))


def test_repeated_builds_do_not_accumulate_tasks() -> None:
    module = example("fan_out_in")
    counts = {len(ajs.build(module).task_ids) for _ in range(3)}
    assert counts == {4}
    assert current_definition() is None


def test_a_failing_body_leaves_no_definition_behind() -> None:
    def broken() -> None:
        boom()
        raise RuntimeError("body failed")

    with pytest.raises(RuntimeError):
        build(broken)
    assert current_definition() is None
    assert build(lambda: boom()).task_ids == ["boom"]


def test_build_inside_a_job_body_is_an_error() -> None:
    inner = ajs.Job(lambda: boom(), name="inner")

    with pytest.raises(ajs.SpecError) as info:
        build(lambda: ajs.spec_from_job(inner))
    assert "cannot be called inside a job body" in str(info.value)
    assert current_definition() is None


# ---- the example jobs ----------------------------------------------------------


def test_linear_example() -> None:
    spec = ajs.build(example("linear")).to_dict()
    assert [t["id"] for t in spec["tasks"]] == ["fetch", "publish", "summarize"]
    assert [(e["from"], e["to"]) for e in spec["edges"]] == [
        ("fetch", "summarize"),
        ("summarize", "publish"),
    ]
    assert spec["schedule"] == {"cron": "0 6 * * MON-FRI", "timezone": "Europe/Lisbon"}


def test_fan_out_in_example() -> None:
    spec = ajs.build(example("fan_out_in")).to_dict()
    tasks = {t["id"]: t for t in spec["tasks"]}
    assert tasks["summarize"]["fanOut"]["items"] == {
        "taskOutput": {"task": "list_docs", "output": "docs"}
    }
    assert tasks["translate"]["fanOut"]["items"] == {"literal": ["en", "pt", "fr"]}
    assert set(tasks["combine"]["inputs"]) == {"summaries", "titles"}
    assert [(e["from"], e["to"]) for e in spec["edges"]] == [
        ("list_docs", "summarize"),
        ("summarize", "combine"),
        ("translate", "combine"),
    ]


def test_conditional_example() -> None:
    spec = ajs.build(example("conditional")).to_dict()
    conditions = {e["to"]: e["condition"] for e in spec["edges"]}
    assert conditions == {
        "answer": {"output": "category", "op": "CONDITION_OP_IN", "value": ["question", "other"]},
        "open_issue": {"output": "category", "op": "CONDITION_OP_EQUALS", "value": "bug"},
        "page_on_call": {"output": "urgent", "op": "CONDITION_OP_IS_TRUE"},
    }


def test_approval_example() -> None:
    spec = ajs.build(example("approval")).to_dict()
    tasks = {t["id"]: t for t in spec["tasks"]}
    assert tasks["review"]["kind"] == "TASK_KIND_APPROVAL"
    assert tasks["review"]["timeouts"] == {"approvalWait": "172800s"}
    conditions = {e["to"]: e["condition"]["op"] for e in spec["edges"] if e["from"] == "review"}
    assert conditions == {
        "publish": "CONDITION_OP_IS_TRUE",
        "notify_author": "CONDITION_OP_IS_FALSE",
    }
