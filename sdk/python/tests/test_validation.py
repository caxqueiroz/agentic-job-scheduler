"""Every validation rule refuses a bad job with a clear message."""

from __future__ import annotations

from collections.abc import Callable
from datetime import timedelta

import pytest

import ajs
from ajs.compiler import cron_problems


def _noop() -> None:
    return None


def _source() -> dict[str, object]:
    return {}


def _sink(text: str) -> None:
    return None


def _scorer(item: str) -> dict[str, bool]:
    return {"ok": True}


def _posonly(a: int, /) -> None:
    return None


def _star(*items: str) -> None:
    return None


def _star_and_kwargs(*items: str, **options: object) -> None:
    return None


noop = ajs.task(id="noop")(_noop)
source = ajs.task(
    id="source",
    outputs={
        "text": {"type": "string"},
        "flag": {"type": "boolean"},
        "n": {"type": "integer"},
        "items": {"type": "array"},
    },
)(_source)
sink = ajs.task(id="sink")(_sink)
scorer = ajs.task(id="scorer", outputs={"ok": {"type": "boolean"}})(_scorer)
posonly = ajs.task(id="posonly")(_posonly)
star = ajs.task(id="star")(_star)
star_and_kwargs = ajs.task(id="star_and_kwargs")(_star_and_kwargs)
review = ajs.approval("review", message="Go?")
close = ajs.wait_for_event("close", timeout=timedelta(hours=10))

SCHEMA = {"type": "object", "properties": {"topic": {"type": "string"}}}


def build(body: Callable[[], object], **job_settings: object) -> ajs.JobSpec:
    name = job_settings.pop("name", "test")
    return ajs.spec_from_job(ajs.Job(body, name=name, **job_settings))  # type: ignore[arg-type]


def problems_of(body: Callable[[], object], **job_settings: object) -> str:
    with pytest.raises(ajs.SpecError) as info:
        build(body, **job_settings)
    return str(info.value)


def with_settings(**settings: object) -> Callable[[], object]:
    """A body with one task that has the given settings."""
    return lambda: ajs.task(id="t", **settings)(_noop)()  # type: ignore[call-overload]


_stale: dict[str, ajs.TaskNode] = {}


def _make_stale() -> None:
    _stale["node"] = noop()


def _local_function_body() -> None:
    def helper() -> None:
        return None

    ajs.task(helper)()


def _cycle() -> None:
    a = noop()
    b = noop.with_id("b")()
    a >> b
    b >> a


def _both_plain_and_conditional() -> None:
    s = source()
    n = noop()
    s >> n
    s.when("flag", is_true=True) >> n


def _two_conditions() -> None:
    s = source()
    n = noop()
    s.when("flag", is_true=True) >> n
    s.when("text", equals="a") >> n


def _stale_dependency() -> None:
    noop.with_id("x")() >> _stale["node"]


def _own_output() -> None:
    node = scorer(item="a")
    node.inputs["item"] = node.output("ok")


GRAPH_CASES: list[tuple[str, Callable[[], object], dict[str, object], str]] = [
    ("cycle", _cycle, {}, "has a cycle: b -> noop -> b"),
    ("self cycle", lambda: (lambda a: a >> a)(noop()), {}, "has a cycle: noop -> noop"),
    ("unknown task from another build", _stale_dependency, {}, "unknown task 'noop'"),
    ("task not called", lambda: noop() >> sink, {}, "'sink' is a task, not a node"),
    ("not a node", lambda: noop() >> "sink", {}, "'sink' is not a task node"),
    ("duplicate id", lambda: (noop(), noop()), {}, "id is used 2 times"),
    ("bad id", lambda: noop.with_id("Bad-Id")(), {}, "task 'Bad-Id': id must match"),
    ("bad job name", noop, {"name": "Bad Name"}, "name 'Bad Name' must match"),
    ("empty job", lambda: None, {}, "has no tasks"),
    (
        "condition on unknown output",
        lambda: source().when("missing", equals=1) >> noop(),
        {},
        "condition on unknown output 'missing' of task 'source'",
    ),
    (
        "conditional and plain edge",
        _both_plain_and_conditional,
        {},
        "edge source -> noop: is declared both with and without a condition",
    ),
    ("two conditions", _two_conditions, {}, "edge source -> noop: has more than one condition"),
]

INPUT_CASES: list[tuple[str, Callable[[], object], dict[str, object], str]] = [
    (
        "unknown parameter",
        lambda: sink(text="x", extra=1),
        {},
        "input 'extra' is not a parameter of _sink(text)",
    ),
    ("missing input", lambda: sink(), {}, "missing input 'text' (required by _sink)"),
    ("positional-only", lambda: posonly(a=1), {}, "parameter 'a' is positional-only"),
    (
        "keyword binding to *args",
        lambda: star(items=["x"]),
        {},
        "parameter 'items' is *items, which cannot take a keyword argument",
    ),
    (
        "fan-out item bound to *args",
        lambda: star.map(over=["x"], item="items"),
        {},
        "parameter 'items' is *items, which cannot take a keyword argument",
    ),
    (
        "undeclared output",
        lambda: sink(text=source().output("nope")),
        {},
        "task 'source' has no output 'nope'",
    ),
    (
        "job input not in schema",
        lambda: sink(text=ajs.job_input("x")),
        {"input_schema": SCHEMA},
        "job_input('x') is not a property of the input_schema (known: topic)",
    ),
    (
        "job input without schema",
        lambda: sink(text=ajs.job_input("x")),
        {},
        "job_input('x') needs the job to declare an input_schema",
    ),
    ("NaN literal", lambda: sink(text=float("nan")), {}, "nan is not a finite number"),
    ("huge integer", lambda: sink(text=2**60), {}, "larger than 2**53"),
    ("non-JSON literal", lambda: sink(text=object()), {}, "object is not a JSON value"),
    ("non-string key", lambda: sink(text={1: "a"}), {}, "object key 1 is not a string"),
    (
        "node instead of output",
        lambda: sink(text=source()),
        {},
        "pass source.output('<name>') to use the output of task 'source'",
    ),
    (
        "own output",
        _own_output,
        {},
        "a task cannot take its own output as input",
    ),
    ("positional argument", lambda: sink("x"), {}, "pass inputs as keyword arguments"),
    (
        "task function defined in a function",
        _local_function_body,
        {},
        "must be defined at module level",
    ),
]

FAN_OUT_CASES: list[tuple[str, Callable[[], object], dict[str, object], str]] = [
    (
        "approval fan-out",
        lambda: review.map(over=[1], item="x"),
        {},
        "approval tasks cannot fan out",
    ),
    (
        "event fan-out",
        lambda: close.map(over=[1], item="x"),
        {},
        "task 'close': an event task cannot fan out",
    ),
    (
        "item is not a parameter",
        lambda: sink.map(over=["a"], item="nope"),
        {},
        "input 'nope' is not a parameter of _sink",
    ),
    (
        "item also bound",
        lambda: sink.map(over=["a"], item="text", text="b"),
        {},
        "input 'text' is the fan-out item and cannot also be bound",
    ),
    (
        "over is not a list",
        lambda: sink.map(over="abc", item="text"),
        {},
        "map(over=...) must be a list, job_input(...) or node.output(...), got str",
    ),
    (
        "over an undeclared output",
        lambda: sink.map(over=source().output("nope"), item="text"),
        {},
        "task 'source' has no output 'nope'",
    ),
    (
        "over an unknown job input",
        lambda: sink.map(over=ajs.job_input("docs"), item="text"),
        {"input_schema": SCHEMA},
        "job_input('docs') is not a property",
    ),
    (
        "branch on fan-out output",
        lambda: scorer.map(over=["a"], item="item").when("ok", is_true=True) >> noop(),
        {},
        "cannot branch on output 'ok' of fan-out task 'scorer'",
    ),
    (
        "negative max_parallel",
        lambda: sink.map(over=["a"], item="text", max_parallel=-1),
        {},
        "max_parallel must be a whole number >= 0, got -1",
    ),
]

CONDITION_CASES: list[tuple[str, Callable[[], object], dict[str, object], str]] = [
    (
        "no operator",
        lambda: source().when("text") >> noop(),
        {},
        "needs exactly one of equals, not_equals, in_, is_true, is_false (got: none)",
    ),
    (
        "two operators",
        lambda: source().when("text", equals="a", not_equals="b") >> noop(),
        {},
        "(got: equals, not_equals)",
    ),
    (
        "non-scalar value",
        lambda: source().when("text", equals=["a"]) >> noop(),
        {},
        "condition values must be scalars",
    ),
    (
        "empty in_",
        lambda: source().when("text", in_=[]) >> noop(),
        {},
        "in_ takes a non-empty list of values",
    ),
    (
        "in_ not a list",
        lambda: source().when("text", in_="a") >> noop(),
        {},
        "in_ takes a non-empty list of values",
    ),
    (
        "is_true with False",
        lambda: source().when("flag", is_true=False) >> noop(),
        {},
        "is_true takes True, got False",
    ),
    (
        "is_true on a string output",
        lambda: source().when("text", is_true=True) >> noop(),
        {},
        "is_true needs a boolean output, but 'text' is string",
    ),
    (
        "value of the wrong type",
        lambda: source().when("n", equals="three") >> noop(),
        {},
        "value 'three' cannot match output 'n' of type integer",
    ),
    (
        "boolean is not an integer",
        lambda: source().when("n", equals=True) >> noop(),
        {},
        "value True cannot match output 'n' of type integer",
    ),
    (
        "in_ item of the wrong type",
        lambda: source().when("text", in_=["a", 1]) >> noop(),
        {},
        "value 1 cannot match output 'text' of type string",
    ),
]

SETTINGS_CASES: list[tuple[str, Callable[[], object], dict[str, object], str]] = [
    ("unknown kind", with_settings(kind="shell"), {}, "kind 'shell' is not one of python, llm"),
    ("zero timeout", with_settings(start_to_close=0), {}, "start_to_close must be greater than"),
    (
        "negative timeout",
        with_settings(start_to_close=timedelta(seconds=-1)),
        {},
        "start_to_close must be greater than zero",
    ),
    ("NaN heartbeat", with_settings(heartbeat=float("nan")), {}, "heartbeat nan is not a finite"),
    (
        "heartbeat not shorter",
        with_settings(start_to_close=10, heartbeat=10),
        {},
        "heartbeat must be shorter than start_to_close",
    ),
    (
        "duration too long",
        with_settings(start_to_close=timedelta(days=4000)),
        {},
        "start_to_close must be at most 10 years",
    ),
    (
        "sub-nanosecond duration",
        with_settings(start_to_close=1e-10),
        {},
        "finer than a nanosecond",
    ),
    (
        "duration as text",
        with_settings(start_to_close="5m"),
        {},
        "start_to_close must be a timedelta or a number of seconds, not str",
    ),
    (
        "boolean duration",
        with_settings(heartbeat=True),
        {},
        "heartbeat must be a timedelta or a number of seconds, not a boolean",
    ),
    ("negative retries", with_settings(retries=-1), {}, "retries must be 0 or more, got -1"),
    ("boolean retries", with_settings(retries=True), {}, "retries must be a whole number"),
    (
        "negative maximum_attempts",
        with_settings(retries=ajs.RetryPolicy(maximum_attempts=-2)),
        {},
        "maximum_attempts must be a whole number >= 0, got -2",
    ),
    (
        "backoff below 1",
        with_settings(retries=ajs.RetryPolicy(backoff_coefficient=0.5)),
        {},
        "backoff_coefficient must be a finite number >= 1, got 0.5",
    ),
    (
        "infinite backoff",
        with_settings(retries=ajs.RetryPolicy(backoff_coefficient=float("inf"))),
        {},
        "backoff_coefficient must be a finite number >= 1, got inf",
    ),
    (
        "initial interval above maximum",
        with_settings(retries=ajs.RetryPolicy(initial_interval=60, maximum_interval=10)),
        {},
        "initial_interval must not be longer than maximum_interval",
    ),
    (
        "non_retryable_errors as text",
        with_settings(retries=ajs.RetryPolicy(non_retryable_errors="ValueError")),
        {},
        "non_retryable_errors must be a list of error type names",
    ),
    (
        "non_retryable_errors as None",
        with_settings(retries=ajs.RetryPolicy(non_retryable_errors=None)),
        {},
        "non_retryable_errors must be a list of error type names",
    ),
    (
        "non_retryable_errors as a number",
        with_settings(retries=ajs.RetryPolicy(non_retryable_errors=5)),
        {},
        "non_retryable_errors must be a list of error type names",
    ),
    (
        "non_retryable_errors as a set",
        with_settings(retries=ajs.RetryPolicy(non_retryable_errors={"ValueError"})),
        {},
        "non_retryable_errors must be a list of error type names",
    ),
    (
        "non_retryable_errors with an empty name",
        with_settings(retries=ajs.RetryPolicy(non_retryable_errors=["ValueError", ""])),
        {},
        "non_retryable_errors must be a list of error type names",
    ),
    (
        "non_retryable_errors with a non-string",
        with_settings(retries=ajs.RetryPolicy(non_retryable_errors=["ValueError", 3])),
        {},
        "non_retryable_errors must be a list of error type names",
    ),
    (
        "approval with retries",
        lambda: ajs.Task(None, task_id="review", kind="approval", retries=2)(),
        {},
        "approval tasks are not retried",
    ),
    (
        "approval with start_to_close",
        lambda: ajs.Task(None, task_id="review", kind="approval", start_to_close=5)(),
        {},
        "approval tasks take a wait, not start_to_close or heartbeat",
    ),
    (
        "approval wait on another kind",
        lambda: ajs.Task(_noop, task_id="t", approval_wait=10)(),
        {},
        "only approval tasks have an approval wait",
    ),
    (
        "approval wait of zero",
        lambda: ajs.approval("review", message="Go?", wait=0)(),
        {},
        "approval wait must be greater than zero",
    ),
    (
        "event name not in form",
        lambda: ajs.wait_for_event("Month", timeout=60)(),
        {},
        "task 'Month': event name 'Month' must match [a-z][a-z0-9_]{0,62}",
    ),
    (
        "event without timeout",
        lambda: ajs.Task(None, task_id="close", kind="event", config={"name": "m"})(),
        {},
        "task 'close': an event task needs a timeout",
    ),
    (
        "event timeout of zero",
        lambda: ajs.wait_for_event("m", timeout=0, task_id="close")(),
        {},
        "task 'close': timeout must be greater than zero",
    ),
    (
        "event accept_since too long",
        lambda: ajs.wait_for_event(
            "m", timeout=60, accept_since=timedelta(hours=481), task_id="close"
        )(),
        {},
        "task 'close': accept_since must be at most 20 days",
    ),
    (
        "event accept_since negative",
        lambda: ajs.wait_for_event("m", timeout=60, accept_since=-1, task_id="close")(),
        {},
        "task 'close': accept_since must not be negative",
    ),
    (
        "event with retries",
        lambda: ajs.Task(
            None, task_id="close", kind="event", event_wait=60, config={"name": "m"}, retries=2
        )(),
        {},
        "task 'close': event tasks are not retried; remove retries",
    ),
    (
        "event with start_to_close",
        lambda: ajs.Task(
            None,
            task_id="close",
            kind="event",
            event_wait=60,
            config={"name": "m"},
            start_to_close=5,
        )(),
        {},
        "task 'close': event tasks take a timeout, not start_to_close or heartbeat",
    ),
    (
        "event that is optional",
        lambda: ajs.Task(
            None,
            task_id="close",
            kind="event",
            event_wait=60,
            config={"name": "m"},
            optional=True,
        )(),
        {},
        "task 'close': event tasks cannot be optional",
    ),
    (
        "event wait on another kind",
        lambda: ajs.Task(_noop, task_id="t", event_wait=10)(),
        {},
        "task 't': only event tasks have an event wait",
    ),
    (
        "python task without function",
        lambda: ajs.Task(None, task_id="t")(),
        {},
        "python tasks need a function",
    ),
    (
        "tool without idempotency",
        with_settings(kind="tool"),
        {},
        "tool tasks must declare idempotency",
    ),
    (
        "not idempotent with retries",
        with_settings(idempotency="not_idempotent", retries=3),
        {},
        "a not_idempotent task must not be retried",
    ),
    (
        "not idempotent with unlimited attempts",
        with_settings(idempotency="not_idempotent", retries=ajs.RetryPolicy(maximum_attempts=0)),
        {},
        "a not_idempotent task must not be retried",
    ),
    (
        "keyed without key",
        with_settings(idempotency="keyed"),
        {},
        "idempotency='keyed' needs an idempotency_key template",
    ),
    (
        "key without keyed",
        with_settings(idempotency="idempotent", idempotency_key="k"),
        {},
        "idempotency_key needs idempotency='keyed'",
    ),
    (
        "unknown placeholder",
        with_settings(idempotency_key="{run_id}-{user}"),
        {},
        "unknown placeholder {user} in idempotency_key",
    ),
    (
        "item_index without fan-out",
        with_settings(idempotency_key="{run_id}-{item_index}"),
        {},
        "{item_index} in idempotency_key only works on fan-out tasks",
    ),
    (
        "placeholder for an unbound input",
        with_settings(idempotency_key="{input.text}"),
        {},
        "unknown placeholder {input.text}",
    ),
    (
        "unbalanced braces",
        with_settings(idempotency_key="{run_id"),
        {},
        "has unbalanced braces",
    ),
    (
        "unknown idempotency mode",
        with_settings(idempotency="maybe"),
        {},
        "idempotency 'maybe' is not one of idempotent, keyed, not_idempotent",
    ),
    ("bad output name", with_settings(outputs=["Bad"]), {}, "output name 'Bad' must match"),
    ("outputs of the wrong type", with_settings(outputs=5), {}, "outputs must be a list of names"),
    (
        "output schema not an object",
        with_settings(outputs={"x": "string"}),
        {},
        "output 'x' schema must be a JSON Schema object",
    ),
    (
        "config not JSON",
        with_settings(config={"x": object()}),
        {},
        "config.x: object is not a JSON value",
    ),
    ("config not a mapping", with_settings(config=[1]), {}, "config must be a mapping"),
]

JOB_CASES: list[tuple[str, Callable[[], object], dict[str, object], str]] = [
    ("cron with 4 fields", noop, {"schedule": "0 * * *"}, "must have 5 fields"),
    ("minute out of range", noop, {"schedule": "60 * * * *"}, "minute field '60': 60 is out of"),
    ("reversed range", noop, {"schedule": "0 5-2 * * *"}, "range '5-2' starts after it ends"),
    ("zero step", noop, {"schedule": "*/0 * * * *"}, "step '0' must be a whole number of at"),
    ("unknown month name", noop, {"schedule": "0 0 1 FOO *"}, "'FOO' is not a number"),
    ("day of week out of range", noop, {"schedule": "0 0 * * 8"}, "8 is out of range 0-7"),
    ("empty list item", noop, {"schedule": "1,,2 * * * *"}, "empty list item"),
    (
        "unknown time zone",
        noop,
        {"schedule": ajs.Schedule("0 0 * * *", timezone="Mars/Olympus")},
        "unknown time zone 'Mars/Olympus'",
    ),
    ("schedule of the wrong type", noop, {"schedule": 5}, "must be a cron string or ajs.Schedule"),
    (
        "unknown overlap policy",
        noop,
        {"schedule": ajs.Schedule("0 0 * * *", overlap="queue")},  # type: ignore[arg-type]
        "overlap must be one of 'skip', 'buffer_one', 'allow_all', not 'queue'",
    ),
    *(
        (
            f"business day n {n}",
            noop,
            {"schedule": ajs.Schedule.business_day(n, at="10:00", calendar="br")},
            f"business day {n} out of range",
        )
        for n in (0, 24, -24)
    ),
    *(
        (
            f"business day at {at!r}",
            noop,
            {"schedule": ajs.Schedule.business_day(1, at=at, calendar="br")},
            "at must be HH:MM",
        )
        for at in ("24:00", "9:00")
    ),
    (
        "calendar name",
        noop,
        {"schedule": ajs.Schedule("0 5 * * *", calendar="BR")},
        'invalid calendar name "BR"',
    ),
    (
        "cron and business day",
        noop,
        {"schedule": ajs.Schedule("0 5 * * *", calendar="br", rule=ajs.BusinessDay(1, "10:00"))},
        "cron or businessDay, not both",
    ),
    (
        "business day without calendar",
        noop,
        {"schedule": ajs.Schedule(rule=ajs.BusinessDay(1, "10:00"))},
        "businessDay needs a calendar",
    ),
    ("neither cron nor business day", noop, {"schedule": ajs.Schedule()}, "must have 5 fields"),
    ("input schema of type string", noop, {"input_schema": {"type": "string"}}, '"type": "object"'),
    ("input schema not a mapping", noop, {"input_schema": ["x"]}, "must be a JSON Schema object"),
    (
        "properties not an object",
        noop,
        {"input_schema": {"type": "object", "properties": []}},
        '"properties" must be an object',
    ),
    (
        "NaN in input schema",
        noop,
        {"input_schema": {"type": "object", "maximum": float("nan")}},
        "input_schema.maximum: nan is not a finite number",
    ),
    ("description not a string", noop, {"description": 3}, "description must be a string"),
]


def _cases(
    cases: list[tuple[str, Callable[[], object], dict[str, object], str]],
) -> list[tuple[Callable[[], object], dict[str, object], str]]:
    return [(body, settings, message) for _, body, settings, message in cases]


def _ids(cases: list[tuple[str, Callable[[], object], dict[str, object], str]]) -> list[str]:
    return [name for name, *_ in cases]


ALL_CASES = GRAPH_CASES + INPUT_CASES + FAN_OUT_CASES + CONDITION_CASES + SETTINGS_CASES + JOB_CASES


@pytest.mark.parametrize(("body", "settings", "message"), _cases(ALL_CASES), ids=_ids(ALL_CASES))
def test_rule_refuses_bad_job(
    body: Callable[[], object], settings: dict[str, object], message: str
) -> None:
    if body is _stale_dependency:
        build(_make_stale)
    text = problems_of(body, **dict(settings))
    assert message in text, text


def test_all_problems_are_reported_together() -> None:
    def body() -> None:
        sink()
        noop.with_id("Bad")()

    text = problems_of(body, name="many")
    assert text.startswith("job 'many' is invalid (2 problems):\n")
    assert "  - task 'sink': missing input 'text'" in text
    assert "  - task 'Bad': id must match" in text


@pytest.mark.parametrize(
    "expr",
    [
        "*/15 * * * *",
        "0 0 1 JAN,jul *",
        "0 9-17/2 * * MON-FRI",
        "0 0 * * 0,7",
        "5/10 * * * *",
        "59 23 31 12 6",
        # Also in validCrons, internal/schedules/cron_test.go: the API accepts
        # exactly what the SDK accepts.
        "* * * * *",
        "0 6 * * MON-FRI",
        "*/15 0-23/2 1,15,31 JAN-jun/2 0-7",
        "59 23 31 12 7",
        "0 0 1 1 SUN",
        "5-5 * * dec sat",
        "0 0 29 2 *",
    ],
)
def test_valid_cron_expressions(expr: str) -> None:
    assert cron_problems(expr) == []


def test_star_args_task_without_bindings_builds() -> None:
    assert build(lambda: star()).task_ids == ["star"]


def test_kwargs_receive_a_name_that_matches_star_args() -> None:
    # With **options, f(items=...) is a valid call: items lands in options.
    spec = build(lambda: star_and_kwargs(items=["x"])).to_dict()
    assert spec["tasks"][0]["inputs"] == {"items": {"literal": ["x"]}}
    assert star_and_kwargs.fn is not None
    star_and_kwargs.fn(items=["x"])


def test_valid_job_builds() -> None:
    spec = build(lambda: sink(text=source().output("text")))
    assert spec.task_ids == ["sink", "source"]


@pytest.mark.parametrize("value", [0, -1])
def test_late_after_must_be_positive(value: int) -> None:
    assert "late_after must be positive" in problems_of(noop, late_after=value)


@pytest.mark.parametrize(
    ("late", "run", "message"),
    [
        (10800, 7200, "late_after (3h) must be shorter than run_timeout (2h)"),
        (7200, 7200, "late_after (2h) must be shorter than run_timeout (2h)"),
        (45, 90, None),
    ],
)
def test_late_after_shorter_than_run_timeout(late: int, run: int, message: str | None) -> None:
    if message is None:
        build(noop, late_after=late, run_timeout=run)
        return
    assert message in problems_of(noop, late_after=late, run_timeout=run)


@pytest.mark.parametrize(
    ("nanos", "text"),
    [
        (10 * 3600, "10h"),
        (5400, "1h30m"),
        (2700, "45m"),
        (30, "30s"),
        (3630, "1h0m30s"),
        (600, "10m"),
    ],
)
def test_short_duration(nanos: int, text: str) -> None:
    from ajs.compiler import short_duration

    assert short_duration(nanos * 1_000_000_000) == text
    assert short_duration(1_500_000_000) == "1.5s"
