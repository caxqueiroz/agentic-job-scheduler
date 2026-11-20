"""The committed fixtures the Go tests decode are what the SDK builds today."""

import json
from typing import Any

import gen_fixtures
import pytest

import ajs
from ajs.normalize import normalize_spec

SPEC_FIXTURES = sorted(
    p.name for p in gen_fixtures.FIXTURES.glob("*.json") if p.name != "jcs_vectors.json"
)


def load(name: str) -> dict[str, Any]:
    data = json.loads((gen_fixtures.FIXTURES / name).read_text(encoding="utf-8"))
    assert isinstance(data, dict)
    return data


def test_fixtures_are_up_to_date() -> None:
    for name, content in gen_fixtures.fixtures().items():
        path = gen_fixtures.FIXTURES / name
        assert path.exists(), f"{path} is missing; run: uv run python tests/gen_fixtures.py"
        assert path.read_text(encoding="utf-8") == content, (
            f"{path} is out of date; run: uv run python tests/gen_fixtures.py"
        )


@pytest.mark.parametrize("name", SPEC_FIXTURES)
def test_python_recomputes_every_recorded_version(name: str) -> None:
    # The Go tests check the same: both languages agree on every fixture.
    spec = load(name)
    assert ajs.compute_version(spec) == spec["version"]


def test_explicit_defaults_fixture_keeps_the_linear_version() -> None:
    linear = load("linear.json")
    explicit = load("explicit_defaults.json")
    assert explicit != linear
    assert explicit["version"] == linear["version"]
    assert ajs.compute_version(explicit) == ajs.compute_version(linear)


def _variant(**changes: Any) -> dict[str, Any]:
    spec = load("linear.json")
    for path, value in changes.items():
        target: Any = spec
        *parents, last = path.split("__")
        for part in parents:
            target = target[int(part)] if part.isdigit() else target[part]
        target[last] = value
    return spec


@pytest.mark.parametrize(
    ("changes", "same"),
    [
        ({"description": ""}, False),
        ({"tasks__0__config": None}, True),
        ({"tasks__0__retry__backoffCoefficient": 0}, True),
        ({"tasks__0__retry__backoffCoefficient": 0.0}, True),
        ({"tasks__0__retry__nonRetryableErrors": []}, True),
        ({"tasks__0__idempotency__key": ""}, True),
        ({"tasks__0__idempotency__mode": 1}, True),
        ({"tasks__0__kind": "TASK_KIND_PYTHON"}, True),
        ({"tasks__0__kind": 1}, True),
        ({"tasks__0__kind": 2}, False),
        ({"tasks__0__timeouts__heartbeat": "30.000s"}, True),
        ({"tasks__0__timeouts__heartbeat": "30.5s"}, False),
        ({"tasks__0__inputs__url__literal": None}, False),
        ({"tasks__0__retry__maximumAttempts": 0}, False),
        ({"edges": []}, False),
    ],
)
def test_spellings_of_the_same_spec_share_a_version(changes: dict[str, Any], same: bool) -> None:
    linear = load("linear.json")
    assert (ajs.compute_version(_variant(**changes)) == linear["version"]) is same


@pytest.mark.parametrize(
    ("name", "old", "new"),
    [
        ("linear.json", '"maximumAttempts": 4', '"maximumAttempts": "4"'),
        ("linear.json", '"maximumAttempts": 4', '"maximumAttempts": 4.0'),
        ("linear.json", '"maximumAttempts": 4', '"maximumAttempts": "4e0"'),
        ("linear.json", '"specFormat": 1', '"specFormat": "1"'),
        ("linear.json", '"backoffCoefficient": 2.0', '"backoffCoefficient": "2"'),
        ("linear.json", '"backoffCoefficient": 2.0', '"backoffCoefficient": "2e0"'),
        ("fan_out_in.json", '"maxParallel": 4', '"maxParallel": "4"'),
    ],
)
def test_number_spellings_keep_the_version(name: str, old: str, new: str) -> None:
    # The Go test TestNumberSpellingsKeepTheVersion checks the same spellings.
    text = (gen_fixtures.FIXTURES / name).read_text(encoding="utf-8")
    assert old in text
    spec = json.loads(text.replace(old, new, 1))
    assert ajs.compute_version(spec) == spec["version"]


@pytest.mark.parametrize(
    ("old", "new"),
    [
        ('"maximumAttempts": 4', '"maximumAttempts": "5"'),
        ('"maximumAttempts": 4', '"maximumAttempts": "4.5"'),
        ('"backoffCoefficient": 2.0', '"backoffCoefficient": "NaN"'),
    ],
)
def test_other_numbers_change_or_break_the_version(old: str, new: str) -> None:
    text = (gen_fixtures.FIXTURES / "linear.json").read_text(encoding="utf-8")
    spec = json.loads(text.replace(old, new, 1))
    try:
        version = ajs.compute_version(spec)
    except ajs.SpecError:
        return
    assert version != spec["version"]


def test_normalize_uses_json_names_and_drops_defaults() -> None:
    spec = {
        "spec_format": 1,
        "name": "x",
        "description": "",
        "schedule": {"cron": "", "timezone": ""},
        "tasks": [
            {
                "id": "a",
                "kind": 0,
                "fan_out": {"item_input": "doc", "max_parallel": 0, "items": {"literal": []}},
                "inputs": {"doc": {"item": {}}, "none": {"literal": None}},
                "retry": {"backoffCoefficient": -0.0},
                "timeouts": {"start_to_close": "0.000000001s"},
                "config": {"zero": 0, "empty": ""},
            }
        ],
        "edges": [{"from": "a", "to": "b", "condition": {"op": "CONDITION_OP_UNSPECIFIED"}}],
    }
    assert normalize_spec(spec) == {
        "specFormat": 1,
        "name": "x",
        "schedule": {},
        "tasks": [
            {
                "id": "a",
                "fanOut": {"itemInput": "doc", "items": {"literal": []}},
                "inputs": {"doc": {"item": {}}, "none": {"literal": None}},
                "retry": {"backoffCoefficient": -0.0},
                "timeouts": {"startToClose": "0.000000001s"},
                "config": {"zero": 0, "empty": ""},
            }
        ],
        "edges": [{"from": "a", "to": "b", "condition": {}}],
    }
