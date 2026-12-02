"""The definition API: decorators, wiring, input bindings and fan-out."""

from __future__ import annotations

import types
from collections.abc import Callable
from datetime import timedelta
from typing import Any

import pytest

import ajs


def _noop() -> None:
    return None


def _consume(payload: object) -> None:
    return None


def _source() -> dict[str, object]:
    return {"text": "hello", "docs": ["a", "b"], "flag": True}


def _sink(text: str, extra: object = None) -> str:
    return f"sink got {text}"


noop = ajs.task(_noop)
a = ajs.task(id="a")(_noop)
b = ajs.task(id="b")(_noop)
c = ajs.task(id="c")(_noop)
source = ajs.task(
    id="source",
    outputs={"text": {"type": "string"}, "docs": {"type": "array"}, "flag": {"type": "boolean"}},
)(_source)
sink = ajs.task(id="sink")(_sink)

SCHEMA = {"type": "object", "properties": {"topic": {"type": "string"}, "docs": {}}}


def build(body: Callable[[], object], **settings: Any) -> dict[str, Any]:
    return ajs.spec_from_job(ajs.Job(body, name="test", **settings)).to_dict()


def edges(spec: dict[str, Any]) -> list[tuple[str, str]]:
    return [(e["from"], e["to"]) for e in spec.get("edges", [])]


def task_doc(spec: dict[str, Any], task_id: str) -> dict[str, Any]:
    for t in spec["tasks"]:
        if t["id"] == task_id:
            assert isinstance(t, dict)
            return t
    raise AssertionError(f"no task {task_id}")


# ---- outside a job body ---------------------------------------------------------


def test_calling_a_task_outside_a_job_runs_the_function() -> None:
    assert sink(text="x") == "sink got x"


def test_approval_outside_a_job_is_an_error() -> None:
    with pytest.raises(ajs.SpecError) as info:
        ajs.approval("review", message="Go?")()
    assert "can only be used inside a job body" in str(info.value)


def test_map_outside_a_job_is_an_error() -> None:
    with pytest.raises(ajs.SpecError) as info:
        sink.map(over=["a"], item="text")
    assert "map() can only be used inside a job body" in str(info.value)


def test_a_job_is_not_called_directly() -> None:
    job = ajs.job(_noop)
    with pytest.raises(ajs.SpecError) as info:
        job()
    assert "use ajs.build(module)" in str(info.value)


def test_decorators_work_with_and_without_arguments() -> None:
    assert noop.id == "_noop"
    assert ajs.task(id="other", retries=1)(_noop).id == "other"
    assert ajs.job(_noop).name == "_noop"
    assert ajs.job(name="named")(_noop).name == "named"


# ---- dependencies --------------------------------------------------------------


@pytest.mark.parametrize(
    ("body", "expected"),
    [
        (lambda: a() >> b(), [("a", "b")]),
        (lambda: a() << b(), [("b", "a")]),
        (lambda: a() >> b() >> c(), [("a", "b"), ("b", "c")]),
        (lambda: a() << b() << c(), [("b", "a"), ("c", "b")]),
        (lambda: a() >> [b(), c()], [("a", "b"), ("a", "c")]),
        (lambda: [a(), b()] >> c(), [("a", "c"), ("b", "c")]),
        (lambda: [a(), b()] << c(), [("c", "a"), ("c", "b")]),
        (lambda: a() << [b(), c()], [("b", "a"), ("c", "a")]),
        (lambda: (a(), b()) >> c(), [("a", "c"), ("b", "c")]),
    ],
    ids=[
        "rshift",
        "lshift",
        "chain",
        "lshift chain",
        "to list",
        "from list",
        "list lshift",
        "lshift list",
        "from tuple",
    ],
)
def test_dependency_operators(body: Callable[[], object], expected: list[tuple[str, str]]) -> None:
    assert edges(build(body)) == expected


def test_operators_return_the_right_hand_side() -> None:
    seen: dict[str, object] = {}

    def body() -> None:
        x, y = a(), b()
        seen["rshift"] = x >> y
        seen["lshift"] = x << c()
        seen["list"] = [x] >> y

    build(body)
    assert isinstance(seen["rshift"], ajs.TaskNode) and seen["rshift"].id == "b"
    assert isinstance(seen["lshift"], ajs.TaskNode) and seen["lshift"].id == "c"
    assert isinstance(seen["list"], ajs.TaskNode) and seen["list"].id == "b"


def test_dependencies_outside_a_job_are_an_error() -> None:
    captured: dict[str, ajs.TaskNode] = {}
    build(lambda: captured.setdefault("n", a()))
    with pytest.raises(ajs.SpecError) as info:
        captured["n"] >> captured["n"]
    assert "only be declared inside a job body" in str(info.value)


def test_binding_an_output_adds_the_edge_once() -> None:
    def body() -> None:
        s = source()
        s >> sink(text=s.output("text"))

    assert edges(build(body)) == [("source", "sink")]


def test_with_id_uses_one_task_twice() -> None:
    spec = build(lambda: a() >> a.with_id("a_again")())
    assert [t["id"] for t in spec["tasks"]] == ["a", "a_again"]
    assert task_doc(spec, "a_again")["function"] == task_doc(spec, "a")["function"]


# ---- input bindings ------------------------------------------------------------


@pytest.mark.parametrize(
    ("value", "binding"),
    [
        ("hello", {"literal": "hello"}),
        (3, {"literal": 3}),
        (2.5, {"literal": 2.5}),
        (None, {"literal": None}),
        (False, {"literal": False}),
        ((1, "two"), {"literal": [1, "two"]}),
        ({"k": [1, {"n": None}]}, {"literal": {"k": [1, {"n": None}]}}),
        (ajs.job_input("topic"), {"jobInput": {"field": "topic"}}),
    ],
    ids=["string", "int", "float", "null", "bool", "tuple", "nested", "job input"],
)
def test_input_bindings(value: object, binding: dict[str, object]) -> None:
    spec = build(lambda: sink(text=value), input_schema=SCHEMA)
    assert task_doc(spec, "sink")["inputs"] == {"text": binding}


def test_task_output_binding() -> None:
    spec = build(lambda: sink(text=source().output("text")))
    assert task_doc(spec, "sink")["inputs"] == {
        "text": {"taskOutput": {"task": "source", "output": "text"}}
    }


def _any(**kwargs: object) -> None:
    return None


def test_kwargs_function_accepts_any_input() -> None:
    flexible = ajs.task(id="flexible")(_any)
    spec = build(lambda: flexible(one=1, two=2))
    assert set(task_doc(spec, "flexible")["inputs"]) == {"one", "two"}


# ---- fan-out and fan-in --------------------------------------------------------


def test_fan_out_over_an_upstream_output_adds_the_edge() -> None:
    def body() -> None:
        docs = source()
        sink.map(over=docs.output("docs"), item="text", max_parallel=2)

    spec = build(body)
    doc = task_doc(spec, "sink")
    assert doc["fanOut"] == {
        "items": {"taskOutput": {"task": "source", "output": "docs"}},
        "itemInput": "text",
        "maxParallel": 2,
    }
    assert doc["inputs"] == {"text": {"item": {}}}
    assert edges(spec) == [("source", "sink")]


def test_fan_out_over_a_literal_list() -> None:
    spec = build(lambda: sink.map(over=("x", "y"), item="text", extra=1))
    doc = task_doc(spec, "sink")
    assert doc["fanOut"] == {"items": {"literal": ["x", "y"]}, "itemInput": "text"}
    assert doc["inputs"] == {"text": {"item": {}}, "extra": {"literal": 1}}
    assert "edges" not in spec


def test_fan_out_over_a_job_input() -> None:
    spec = build(lambda: sink.map(over=ajs.job_input("docs"), item="text"), input_schema=SCHEMA)
    assert task_doc(spec, "sink")["fanOut"]["items"] == {"jobInput": {"field": "docs"}}


def test_fan_out_over_an_empty_list_is_allowed() -> None:
    spec = build(lambda: sink.map(over=[], item="text"))
    assert task_doc(spec, "sink")["fanOut"]["items"] == {"literal": []}


def test_fan_in_binds_the_mapped_output() -> None:
    mapped = ajs.task(id="mapped", outputs=["summary"])(_sink)

    def body() -> None:
        each = mapped.map(over=["a", "b"], item="text")
        sink(text=each.output("summary"))

    spec = build(body)
    assert edges(spec) == [("mapped", "sink")]
    assert task_doc(spec, "sink")["inputs"]["text"] == {
        "taskOutput": {"task": "mapped", "output": "summary"}
    }


def test_fan_out_item_in_idempotency_key() -> None:
    keyed = ajs.task(id="keyed", idempotency_key="{run_id}-{item_index}-{input.extra}")(_sink)
    spec = build(lambda: keyed.map(over=["a"], item="text", extra=1))
    assert task_doc(spec, "keyed")["idempotency"] == {
        "mode": "IDEMPOTENCY_MODE_KEYED",
        "key": "{run_id}-{item_index}-{input.extra}",
    }


# ---- conditions ----------------------------------------------------------------


@pytest.mark.parametrize(
    ("operator", "value", "condition"),
    [
        ("equals", "hi", {"op": "CONDITION_OP_EQUALS", "value": "hi"}),
        ("not_equals", "hi", {"op": "CONDITION_OP_NOT_EQUALS", "value": "hi"}),
        ("in_", ("hi", "ho"), {"op": "CONDITION_OP_IN", "value": ["hi", "ho"]}),
    ],
)
def test_conditions_on_a_text_output(
    operator: str, value: object, condition: dict[str, object]
) -> None:
    spec = build(lambda: source().when("text", **{operator: value}) >> sink(text="x"))
    assert spec["edges"] == [
        {"from": "source", "to": "sink", "condition": {"output": "text", **condition}}
    ]


@pytest.mark.parametrize("operator", ["is_true", "is_false"])
def test_boolean_conditions(operator: str) -> None:
    spec = build(lambda: source().when("flag", **{operator: True}) >> sink(text="x"))
    assert spec["edges"][0]["condition"] == {
        "output": "flag",
        "op": f"CONDITION_OP_{operator.upper()}",
    }


def test_condition_with_lshift_and_a_binding_on_the_same_edge() -> None:
    def body() -> None:
        s = source()
        sink(text=s.output("text")) << s.when("flag", is_true=True)

    spec = build(body)
    assert len(spec["edges"]) == 1
    assert spec["edges"][0]["condition"]["op"] == "CONDITION_OP_IS_TRUE"


def test_branch_to_several_tasks() -> None:
    spec = build(lambda: source().when("flag", is_false=True) >> [a(), b()])
    assert edges(spec) == [("source", "a"), ("source", "b")]


# ---- settings in the spec ------------------------------------------------------


def test_settings_are_written_in_proto3_json() -> None:
    from datetime import timedelta

    tuned = ajs.task(
        id="tuned",
        retries=ajs.RetryPolicy(
            maximum_attempts=3,
            initial_interval=0.5,
            backoff_coefficient=2,
            maximum_interval=timedelta(minutes=2),
            non_retryable_errors=["B", "A", "B"],
        ),
        start_to_close=timedelta(seconds=90, microseconds=1),
        heartbeat=0.000000001,
        outputs={"z": {"type": "string"}, "a": {}},
        config={"k": "v"},
    )(_noop)
    doc = task_doc(build(lambda: tuned()), "tuned")
    assert doc == {
        "id": "tuned",
        "kind": "TASK_KIND_PYTHON",
        "function": "test_definition:_noop",
        "retry": {
            "maximumAttempts": 3,
            "initialInterval": "0.500s",
            "backoffCoefficient": 2.0,
            "maximumInterval": "120s",
            "nonRetryableErrors": ["A", "B"],
        },
        "timeouts": {"startToClose": "90.000001s", "heartbeat": "0.000000001s"},
        "idempotency": {"mode": "IDEMPOTENCY_MODE_IDEMPOTENT"},
        "outputs": [{"name": "a", "schema": {}}, {"name": "z", "schema": {"type": "string"}}],
        "config": {"k": "v"},
    }


@pytest.mark.parametrize(
    ("retries", "attempts"),
    [(0, 1), (2, 3), (ajs.RetryPolicy(maximum_attempts=0), None)],
)
def test_retries_count_after_the_first_attempt(retries: object, attempts: int | None) -> None:
    retrying = ajs.Task(_noop, task_id="t", retries=retries)
    doc = task_doc(build(lambda: retrying()), "t")
    assert doc["retry"].get("maximumAttempts") == attempts


def test_not_idempotent_tasks_run_at_most_once() -> None:
    doc = task_doc(build(lambda: ajs.task(id="t", idempotency="not_idempotent")(_noop)()), "t")
    assert doc["retry"] == {"maximumAttempts": 1}
    assert doc["idempotency"] == {"mode": "IDEMPOTENCY_MODE_NOT_IDEMPOTENT"}


def test_kind_helpers() -> None:
    llm = ajs.llm_task(id="llm", model="stub-model", config={"temperature": 0})(_noop)
    tool = ajs.tool_task(id="tool", tool="search", idempotency="idempotent")(_noop)
    gate = ajs.approval("gate", message="Ship it?")
    spec = build(lambda: [llm(), tool()] >> gate())
    assert task_doc(spec, "llm")["kind"] == "TASK_KIND_LLM"
    assert task_doc(spec, "llm")["config"] == {"model": "stub-model", "temperature": 0}
    assert task_doc(spec, "tool")["config"] == {"tool": "search"}
    gate_doc = task_doc(spec, "gate")
    assert gate_doc["kind"] == "TASK_KIND_APPROVAL"
    assert "function" not in gate_doc
    assert [o["name"] for o in gate_doc["outputs"]] == ["approved", "comment"]


def test_wait_for_event_compiles_to_an_event_task() -> None:
    close = ajs.wait_for_event(
        "month_end_close", timeout=timedelta(hours=10), accept_since=timedelta(days=5)
    )
    report = ajs.task(id="report")(_noop)
    spec = build(lambda: close() >> report())
    doc = task_doc(spec, "month_end_close")
    assert doc["kind"] == "TASK_KIND_EVENT"
    assert "function" not in doc
    assert doc["config"] == {"name": "month_end_close", "accept_since": "432000s"}
    assert doc["timeouts"] == {"eventWait": "36000s"}
    assert {o["name"]: o.get("schema") for o in doc["outputs"]} == {
        "body": {},
        "event_id": {"type": "string"},
        "received_at": {"type": "string"},
    }
    assert {name: dict(schema) for name, schema in ajs.definition.EVENT_OUTPUTS.items()} == {
        "event_id": {"type": "string"},
        "received_at": {"type": "string"},
        "body": {},
    }


def test_wait_for_event_without_accept_since_has_only_its_name() -> None:
    for since in (None, 0, timedelta(0)):
        close = ajs.wait_for_event("m", timeout=60, accept_since=since, task_id="close")
        doc = task_doc(build(close.__call__), "close")
        assert doc["config"] == {"name": "m"}
        assert doc["timeouts"] == {"eventWait": "60s"}


def test_event_body_can_be_bound_downstream() -> None:
    close = ajs.wait_for_event("month_end_close", timeout=3600, task_id="close")
    report = ajs.task(id="report")(_consume)

    def body() -> None:
        node = close()
        report(payload=node.output("body"))

    doc = task_doc(build(body), "report")
    assert doc["inputs"] == {"payload": {"taskOutput": {"task": "close", "output": "body"}}}


def test_defaults_are_left_out() -> None:
    spec = build(lambda: a())
    assert spec["tasks"] == [
        {
            "id": "a",
            "kind": "TASK_KIND_PYTHON",
            "function": "test_definition:_noop",
            "idempotency": {"mode": "IDEMPOTENCY_MODE_IDEMPOTENT"},
        }
    ]
    assert set(spec) == {"specFormat", "name", "tasks", "version"}


def test_schedule_and_job_fields() -> None:
    spec = build(
        lambda: a(),
        description="Runs daily.",
        input_schema=SCHEMA,
        schedule=ajs.Schedule("0  6 * * *", timezone="Europe/Lisbon"),
    )
    assert spec["schedule"] == {"cron": "0 6 * * *", "timezone": "Europe/Lisbon"}
    assert spec["description"] == "Runs daily."
    assert spec["inputSchema"] == SCHEMA
    assert spec["specFormat"] == 1


@pytest.mark.parametrize(
    ("overlap", "want"),
    [
        ("skip", None),
        ("buffer_one", "OVERLAP_POLICY_BUFFER_ONE"),
        ("allow_all", "OVERLAP_POLICY_ALLOW_ALL"),
    ],
)
def test_schedule_overlap(overlap: ajs.OverlapPolicy, want: str | None) -> None:
    spec = build(lambda: a(), schedule=ajs.Schedule("0 6 * * *", overlap=overlap))
    assert spec["schedule"].get("overlap") == want
    assert ajs.compute_version(spec) == spec["version"]


def test_schedule_with_calendar() -> None:
    spec = build(
        lambda: a(), schedule=ajs.Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br")
    )
    assert spec["schedule"] == {
        "cron": "0 5 * * *",
        "timezone": "America/Sao_Paulo",
        "calendar": "br",
    }


def test_schedule_business_day() -> None:
    schedule = ajs.Schedule.business_day(1, at="10:00", timezone="America/Sao_Paulo", calendar="br")
    assert schedule.rule == ajs.BusinessDay(1, "10:00")
    spec = build(lambda: a(), schedule=schedule)
    assert spec["schedule"] == {
        "timezone": "America/Sao_Paulo",
        "calendar": "br",
        "businessDay": {"n": 1, "at": "10:00"},
    }


def test_schedule_without_calendar_unchanged() -> None:
    spec = build(lambda: a(), schedule=ajs.Schedule("0 5 * * *"))
    assert spec["schedule"] == {"cron": "0 5 * * *", "timezone": "UTC"}


def test_overlap_version_matches_go() -> None:
    # Same spec and version as internal/jobspec/overlap_test.go.
    spec = {
        "specFormat": 1,
        "name": "nightly",
        "schedule": {
            "cron": "0 2 * * *",
            "timezone": "UTC",
            "overlap": "OVERLAP_POLICY_BUFFER_ONE",
        },
        "tasks": [
            {
                "id": "a",
                "kind": "TASK_KIND_PYTHON",
                "function": "m:a",
                "idempotency": {"mode": "IDEMPOTENCY_MODE_IDEMPOTENT"},
            }
        ],
    }
    assert ajs.compute_version(spec) == (
        "sha256:5cfd24537d1021428fd2ca414643bca58598c0b0d5fe7a13ef7fe32d26539e55"
    )


def test_skip_overlap_keeps_the_version() -> None:
    plain = build(lambda: a(), schedule="0 6 * * *")
    skip = build(lambda: a(), schedule=ajs.Schedule("0 6 * * *", overlap="skip"))
    assert plain["version"] == skip["version"]


# ---- building modules ----------------------------------------------------------


def _module(**members: object) -> types.ModuleType:
    module = types.ModuleType(__name__)
    for name, value in members.items():
        setattr(module, name, value)
    return module


def test_build_picks_the_only_job() -> None:
    module = _module(first=ajs.job(name="first")(lambda: a()))
    assert ajs.build(module).name == "first"


def test_build_needs_a_name_when_there_are_several_jobs() -> None:
    module = _module(
        first=ajs.job(name="first")(lambda: a()), second=ajs.job(name="second")(lambda: b())
    )
    with pytest.raises(ajs.SpecError) as info:
        ajs.build(module)
    assert "defines several jobs ('first', 'second'); pass job=<name>" in str(info.value)
    assert ajs.build(module, job="second").name == "second"
    assert [s.name for s in ajs.build_all(module)] == ["first", "second"]
    with pytest.raises(ajs.SpecError) as info:
        ajs.build(module, job="third")
    assert "has no job named 'third'" in str(info.value)


def test_build_without_jobs_is_an_error() -> None:
    with pytest.raises(ajs.SpecError) as info:
        ajs.build(_module())
    assert "defines no job" in str(info.value)


def test_build_ignores_jobs_imported_from_other_modules() -> None:
    import linear

    module = _module(linear=linear.linear, own=ajs.job(name="own")(lambda: a()))
    assert [j.name for j in ajs.jobs_in(module)] == ["own"]


def test_build_takes_a_module() -> None:
    with pytest.raises(ajs.SpecError) as info:
        ajs.build("linear")  # type: ignore[arg-type]
    assert "ajs.build takes a module, got str" in str(info.value)


def test_build_all_refuses_duplicate_job_names() -> None:
    module = _module(one=ajs.job(name="same")(lambda: a()), two=ajs.job(name="same")(lambda: b()))
    with pytest.raises(ajs.SpecError) as info:
        ajs.build_all(module)
    assert "defines job 'same' more than once" in str(info.value)
