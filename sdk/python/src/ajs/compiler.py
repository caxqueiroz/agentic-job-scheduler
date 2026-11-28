"""Turn a job definition into the proto3 JSON job spec, checking every rule.

All problems are collected and raised together as one :class:`SpecError`.
The output uses the proto3 JSON mapping of ``ajs.v1.JobSpec``
(proto/ajs/v1/jobspec.proto): lowerCamelCase names, enum value names,
durations as ``"1.500s"`` and default values left out.
"""

from __future__ import annotations

import inspect
import math
import re
import zoneinfo
from collections.abc import Mapping, Sequence
from datetime import timedelta
from decimal import Decimal, InvalidOperation
from typing import Final, TypeGuard

from ajs.definition import (
    APPROVAL_OUTPUTS,
    EVENT_OUTPUTS,
    KINDS,
    BusinessDay,
    ConditionDef,
    Definition,
    EdgeDef,
    FanOutDef,
    JobInput,
    OutputRef,
    RetryPolicy,
    Schedule,
    Task,
    TaskNode,
)
from ajs.errors import SpecError
from ajs.jcs import MAX_SAFE_INTEGER, JSONValue, canonicalize
from ajs.normalize import format_duration

SPEC_FORMAT: Final = 1

ID_PATTERN: Final = re.compile(r"^[a-z][a-z0-9_]{0,62}$")
JOB_NAME_PATTERN: Final = re.compile(r"^[a-z][a-z0-9_-]{0,62}$")
OUTPUT_PATTERN: Final = re.compile(r"^[a-z_][a-z0-9_]{0,62}$")
PLACEHOLDER: Final = re.compile(r"\{([^{}]*)\}")

MAX_UINT32: Final = 2**32 - 1
NANOS_PER_SECOND: Final = 10**9
MAX_DURATION_NANOS: Final = 10 * 366 * 24 * 3600 * NANOS_PER_SECOND
MAX_ACCEPT_SINCE_NANOS: Final = 480 * 3600 * NANOS_PER_SECOND
EVENT_NAME: Final = re.compile(r"[a-z][a-z0-9_]{0,62}")

KIND_ENUM: Final = {k: f"TASK_KIND_{k.upper()}" for k in KINDS}
IDEMPOTENCY_ENUM: Final = {
    "idempotent": "IDEMPOTENCY_MODE_IDEMPOTENT",
    "not_idempotent": "IDEMPOTENCY_MODE_NOT_IDEMPOTENT",
    "keyed": "IDEMPOTENCY_MODE_KEYED",
}
CONDITION_ENUM: Final = {
    "equals": "CONDITION_OP_EQUALS",
    "not_equals": "CONDITION_OP_NOT_EQUALS",
    "in_": "CONDITION_OP_IN",
    "is_true": "CONDITION_OP_IS_TRUE",
    "is_false": "CONDITION_OP_IS_FALSE",
}

MONTHS: Final = ("JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC")
DAYS: Final = ("SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT")
CRON_FIELDS: Final[tuple[tuple[str, int, int, Mapping[str, int]], ...]] = (
    ("minute", 0, 59, {}),
    ("hour", 0, 23, {}),
    ("day of month", 1, 31, {}),
    ("month", 1, 12, {name: i + 1 for i, name in enumerate(MONTHS)}),
    ("day of week", 0, 7, {name: i for i, name in enumerate(DAYS)}),
)

type JSONObject = dict[str, JSONValue]


class _Problems:
    def __init__(self) -> None:
        self.items: list[str] = []

    def add(self, where: str, message: str) -> None:
        self.items.append(f"{where}: {message}")


# ---- JSON values ---------------------------------------------------------------


def to_json(value: object, where: str) -> JSONValue:
    """Return ``value`` as plain JSON (tuples become lists) or raise SpecError."""
    if value is None or isinstance(value, bool | str):
        if isinstance(value, str):
            _check_text(value, where)
        return value
    if isinstance(value, int):
        if abs(value) > MAX_SAFE_INTEGER:
            raise SpecError([f"{where}: integer {value} is larger than 2**53; pass it as a string"])
        return value
    if isinstance(value, float):
        if not math.isfinite(value):
            raise SpecError([f"{where}: {value!r} is not a finite number"])
        return value
    if isinstance(value, Mapping):
        out: JSONObject = {}
        for key, item in value.items():
            if not isinstance(key, str):
                raise SpecError([f"{where}: object key {key!r} is not a string"])
            _check_text(key, where)
            out[key] = to_json(item, f"{where}.{key}")
        return out
    if isinstance(value, list | tuple):
        return [to_json(item, f"{where}[{i}]") for i, item in enumerate(value)]
    raise SpecError([f"{where}: {type(value).__name__} is not a JSON value"])


def _check_text(text: str, where: str) -> None:
    try:
        text.encode("utf-8")
    except UnicodeEncodeError as err:
        raise SpecError([f"{where}: string {text!r} is not valid Unicode"]) from err


def _json_or_problem(value: object, where: str, problems: _Problems) -> JSONValue | None:
    try:
        return to_json(value, where)
    except SpecError as err:
        problems.items.extend(err.problems)
        return None


# ---- durations -----------------------------------------------------------------


def duration_nanos(value: object) -> int:
    """Convert a timedelta or a number of seconds to nanoseconds (> 0)."""
    if isinstance(value, bool):
        raise ValueError("must be a timedelta or a number of seconds, not a boolean")
    if isinstance(value, timedelta):
        seconds = value.days * 86400 + value.seconds
        nanos = seconds * NANOS_PER_SECOND + value.microseconds * 1000
    elif isinstance(value, int):
        nanos = value * NANOS_PER_SECOND
    elif isinstance(value, float):
        if not math.isfinite(value):
            raise ValueError(f"{value!r} is not a finite number of seconds")
        try:
            exact = Decimal(repr(value)) * NANOS_PER_SECOND
        except InvalidOperation as err:  # pragma: no cover - repr of a finite float parses
            raise ValueError(f"{value!r} is not a number of seconds") from err
        if exact != exact.to_integral_value():
            raise ValueError(f"{value!r} seconds is finer than a nanosecond")
        nanos = int(exact)
    else:
        raise ValueError(f"must be a timedelta or a number of seconds, not {type(value).__name__}")
    if nanos <= 0:
        raise ValueError("must be greater than zero")
    if nanos > MAX_DURATION_NANOS:
        raise ValueError("must be at most 10 years")
    return nanos


def _duration(value: object, where: str, name: str, problems: _Problems) -> int | None:
    if value is None:
        return None
    try:
        return duration_nanos(value)
    except ValueError as err:
        problems.add(where, f"{name} {err}")
        return None


def short_duration(nanos: int) -> str:
    """Format nanoseconds like Go's ``time.Duration.String`` without trailing zero
    units (``10h``, ``1h30m``, ``45m``, ``30s``, ``1h0m30s``); the twin of
    ``jobspec.ShortDuration``, so the SDK and the API word a problem alike."""
    sign = "-" if nanos < 0 else ""
    n = abs(nanos)
    if n == 0:
        return "0s"
    if n < 1_000:
        return f"{sign}{n}ns"
    if n < 1_000_000:
        return f"{sign}{_trim(n, 1_000)}\u00b5s"
    if n < 1_000_000_000:
        return f"{sign}{_trim(n, 1_000_000)}ms"
    hours, rest = divmod(n, 3_600 * 1_000_000_000)
    minutes, rest = divmod(rest, 60 * 1_000_000_000)
    text = f"{_trim(rest, 1_000_000_000)}s"
    if hours:
        text = f"{hours}h{minutes}m{text}"
    elif minutes:
        text = f"{minutes}m{text}"
    for tail in ("m0s", "h0m"):
        if text.endswith(tail):
            text = text.removesuffix(tail[-2:])
    return sign + text


def _trim(value: int, unit: int) -> str:
    whole, frac = divmod(value, unit)
    if not frac:
        return str(whole)
    digits = len(str(unit)) - 1
    return f"{whole}.{frac:0{digits}d}".rstrip("0")


# ---- job-level settings ----------------------------------------------------------


def cron_problems(expr: str) -> list[str]:
    """Return what is wrong with a five-field cron expression (empty if valid)."""
    fields = expr.split()
    if len(fields) != len(CRON_FIELDS):
        return [
            f"cron {expr!r} must have 5 fields (minute hour day-of-month month day-of-week), "
            f"got {len(fields)}"
        ]
    found: list[str] = []
    for text, (name, low, high, names) in zip(fields, CRON_FIELDS, strict=True):
        for item in text.split(","):
            problem = _cron_item_problem(item, low, high, names)
            if problem:
                found.append(f"cron {expr!r}: {name} field {text!r}: {problem}")
    return found


def _cron_value(text: str, low: int, high: int, names: Mapping[str, int]) -> int | str:
    upper = text.upper()
    if upper in names:
        return names[upper]
    if not text.isdigit():
        return f"{text!r} is not a number"
    value = int(text)
    if not low <= value <= high:
        return f"{value} is out of range {low}-{high}"
    return value


def _cron_item_problem(item: str, low: int, high: int, names: Mapping[str, int]) -> str | None:
    if not item:
        return "empty list item"
    base, slash, step = item.partition("/")
    if slash and (not step.isdigit() or int(step) < 1):
        return f"step {step!r} must be a whole number of at least 1"
    if base == "*":
        return None
    start_text, dash, end_text = base.partition("-")
    start = _cron_value(start_text, low, high, names)
    if isinstance(start, str):
        return start
    if not dash:
        return None
    end = _cron_value(end_text, low, high, names)
    if isinstance(end, str):
        return end
    if start > end:
        return f"range {base!r} starts after it ends"
    return None


#: Calendar names; mirrors calendarName in internal/schedules/schedules.go.
_CALENDAR_NAME: Final = re.compile(r"[a-z][a-z0-9-]{0,62}")
#: HH:MM, 00:00 to 23:59; mirrors timeOfDay in internal/schedules/schedules.go.
_TIME_OF_DAY: Final = re.compile(r"([01][0-9]|2[0-3]):[0-5][0-9]")
#: Mirrors calendar.MaxN in internal/calendar/calendar.go.
_MAX_BUSINESS_DAY: Final = 23


def _business_day(rule: object, problems: _Problems) -> JSONObject | None:
    if not isinstance(rule, BusinessDay):
        problems.add("schedule", "rule must be an ajs.BusinessDay(n, at)")
        return None
    n, at = rule.n, rule.at
    ok = True
    if isinstance(n, bool) or not isinstance(n, int) or n == 0 or abs(n) > _MAX_BUSINESS_DAY:
        problems.add(
            "schedule",
            f"businessDay: business day {n} out of range: use 1..{_MAX_BUSINESS_DAY}, "
            f"or -1..-{_MAX_BUSINESS_DAY} from the end of the month",
        )
        ok = False
    if not isinstance(at, str) or not _TIME_OF_DAY.fullmatch(at):
        problems.add("schedule", f"businessDay: at must be HH:MM (00:00 to 23:59), not {at!r}")
        ok = False
    return {"n": n, "at": at} if ok else None


def _schedule(value: object, problems: _Problems) -> JSONObject | None:
    if value is None:
        return None
    if isinstance(value, str):
        value = Schedule(value)
    if not isinstance(value, Schedule):
        problems.add("schedule", "must be a cron string or ajs.Schedule(cron, timezone)")
        return None
    if not isinstance(value.cron, str) or not isinstance(value.timezone, str):
        problems.add("schedule", "cron and timezone must be strings")
        return None
    out: JSONObject = {}
    business_day: JSONObject | None = None
    calendar = value.calendar
    if calendar is not None and (
        not isinstance(calendar, str) or not _CALENDAR_NAME.fullmatch(calendar)
    ):
        problems.add(
            "schedule",
            f'invalid calendar name "{calendar}": use lower-case letters, digits and '
            "hyphens, starting with a letter",
        )
    if value.rule is not None and value.cron:
        problems.add("schedule", "give cron or businessDay, not both")
    elif value.rule is not None:
        if not calendar:
            problems.add("schedule", "businessDay needs a calendar")
        business_day = _business_day(value.rule, problems)
    else:
        for problem in cron_problems(value.cron):
            problems.add("schedule", problem)
        out["cron"] = " ".join(value.cron.split())
    try:
        zoneinfo.ZoneInfo(value.timezone)
    except (zoneinfo.ZoneInfoNotFoundError, ValueError):
        problems.add(
            "schedule", f"unknown time zone {value.timezone!r}; use an IANA name like 'UTC'"
        )
    out["timezone"] = value.timezone
    if calendar:
        out["calendar"] = calendar
    if business_day is not None:
        out["businessDay"] = business_day
    overlap = _OVERLAP.get(value.overlap) if isinstance(value.overlap, str) else None
    if overlap is None:
        names = ", ".join(map(repr, _OVERLAP))
        problems.add("schedule", f"overlap must be one of {names}, not {value.overlap!r}")
    elif overlap:
        out["overlap"] = overlap
    return out


#: SDK overlap names -> proto enum names. Skip is the default and is left out.
_OVERLAP: Final[Mapping[str, str]] = {
    "skip": "",
    "buffer_one": "OVERLAP_POLICY_BUFFER_ONE",
    "allow_all": "OVERLAP_POLICY_ALLOW_ALL",
}


def _input_schema(value: object, problems: _Problems) -> JSONObject | None:
    if value is None:
        return None
    schema = _json_or_problem(value, "input_schema", problems)
    if schema is None:
        return None
    if not isinstance(schema, dict):
        problems.add("input_schema", "must be a JSON Schema object")
        return None
    if schema.get("type") != "object":
        problems.add("input_schema", 'must have "type": "object"')
    if "properties" in schema and not isinstance(schema["properties"], dict):
        problems.add("input_schema", '"properties" must be an object')
    return schema


def _input_fields(schema: JSONObject | None) -> set[str] | None:
    if schema is None:
        return None
    properties = schema.get("properties")
    return set(properties) if isinstance(properties, dict) else set()


# ---- tasks ---------------------------------------------------------------------


def _outputs(task: Task, where: str, problems: _Problems) -> dict[str, JSONValue | None]:
    """Return declared outputs by name (schema or None)."""
    if task.kind == "approval":
        return {name: dict(schema) for name, schema in APPROVAL_OUTPUTS.items()}
    if task.kind == "event":
        return {name: dict(schema) for name, schema in EVENT_OUTPUTS.items()}
    raw = task.outputs
    if raw is None:
        return {}
    pairs: list[tuple[object, object]]
    if isinstance(raw, Mapping):
        pairs = list(raw.items())
    elif isinstance(raw, list | tuple):
        pairs = [(name, None) for name in raw]
    else:
        problems.add(where, "outputs must be a list of names or a mapping of name to JSON Schema")
        return {}
    result: dict[str, JSONValue | None] = {}
    for name, schema in pairs:
        if not isinstance(name, str) or not OUTPUT_PATTERN.match(name):
            problems.add(where, f"output name {name!r} must match {OUTPUT_PATTERN.pattern}")
            continue
        if schema is None:
            result[name] = None
            continue
        converted = _json_or_problem(schema, f"{where} output {name!r} schema", problems)
        if converted is not None and not isinstance(converted, dict):
            problems.add(where, f"output {name!r} schema must be a JSON Schema object")
            continue
        result[name] = converted
    return result


def _is_uint32(value: object) -> TypeGuard[int]:
    return isinstance(value, int) and not isinstance(value, bool) and 0 <= value <= MAX_UINT32


def _retry(task: Task, mode: str | None, where: str, problems: _Problems) -> JSONObject | None:
    raw = task.retries
    if raw is None:
        # Temporal retries without limit by default; a task with side effects
        # must run at most once.
        return {"maximumAttempts": 1} if mode == "not_idempotent" else None
    if task.kind == "approval":
        problems.add(where, "approval tasks are not retried; remove retries")
        return None
    if task.kind == "event":
        problems.add(where, "event tasks are not retried; remove retries")
        return None
    if isinstance(raw, bool) or not isinstance(raw, int | RetryPolicy):
        problems.add(where, "retries must be a whole number of retries or an ajs.RetryPolicy")
        return None
    if isinstance(raw, int):
        if raw < 0:
            problems.add(where, f"retries must be 0 or more, got {raw}")
            return None
        policy = RetryPolicy(maximum_attempts=raw + 1)
    else:
        policy = raw
    out: JSONObject = {}
    attempts = policy.maximum_attempts
    if not _is_uint32(attempts):
        problems.add(where, f"maximum_attempts must be a whole number >= 0, got {attempts!r}")
    elif attempts:
        out["maximumAttempts"] = attempts
    initial = _duration(policy.initial_interval, where, "initial_interval", problems)
    maximum = _duration(policy.maximum_interval, where, "maximum_interval", problems)
    if initial is not None:
        out["initialInterval"] = format_duration(initial)
    if maximum is not None:
        out["maximumInterval"] = format_duration(maximum)
    if initial is not None and maximum is not None and initial > maximum:
        problems.add(where, "initial_interval must not be longer than maximum_interval")
    backoff = policy.backoff_coefficient
    if backoff is not None:
        if (
            isinstance(backoff, bool)
            or not isinstance(backoff, int | float)
            or not math.isfinite(backoff)
            or backoff < 1
        ):
            problems.add(
                where, f"backoff_coefficient must be a finite number >= 1, got {backoff!r}"
            )
        else:
            out["backoffCoefficient"] = float(backoff)
    errors: object = policy.non_retryable_errors
    if not isinstance(errors, list | tuple) or not all(isinstance(e, str) and e for e in errors):
        problems.add(where, "non_retryable_errors must be a list of error type names")
    elif errors:
        out["nonRetryableErrors"] = sorted(set(errors))
    if mode == "not_idempotent" and attempts != 1:
        problems.add(
            where,
            "a not_idempotent task must not be retried: set retries=0 or make it "
            "idempotent (idempotency='keyed' with an idempotency_key)",
        )
    return out


def _timeouts(task: Task, where: str, problems: _Problems) -> JSONObject | None:
    start = _duration(task.start_to_close, where, "start_to_close", problems)
    heartbeat = _duration(task.heartbeat, where, "heartbeat", problems)
    wait = _duration(task.approval_wait, where, "approval wait", problems)
    event_wait = _duration(task.event_wait, where, "timeout", problems)
    if task.kind == "approval":
        if start is not None or heartbeat is not None:
            problems.add(where, "approval tasks take a wait, not start_to_close or heartbeat")
    elif wait is not None:
        problems.add(where, "only approval tasks have an approval wait")
    if task.kind == "event":
        if start is not None or heartbeat is not None:
            problems.add(where, "event tasks take a timeout, not start_to_close or heartbeat")
        if task.event_wait is None:
            problems.add(where, "an event task needs a timeout")
    elif task.event_wait is not None:
        problems.add(where, "only event tasks have an event wait")
    if start is not None and heartbeat is not None and heartbeat >= start:
        problems.add(where, "heartbeat must be shorter than start_to_close")
    out: JSONObject = {}
    if start is not None:
        out["startToClose"] = format_duration(start)
    if heartbeat is not None:
        out["heartbeat"] = format_duration(heartbeat)
    if wait is not None:
        out["approvalWait"] = format_duration(wait)
    if event_wait is not None:
        out["eventWait"] = format_duration(event_wait)
    return out or None


def _idempotency_mode(task: Task, where: str, problems: _Problems) -> str | None:
    mode, key = task.idempotency, task.idempotency_key
    if mode is not None and mode not in IDEMPOTENCY_ENUM:
        problems.add(
            where,
            f"idempotency {mode!r} is not one of {', '.join(sorted(IDEMPOTENCY_ENUM))}",
        )
        return None
    if key is not None and mode is None:
        return "keyed"
    if mode is None:
        if task.kind == "tool":
            problems.add(
                where,
                "tool tasks must declare idempotency ('idempotent', 'not_idempotent' or "
                "'keyed' with an idempotency_key)",
            )
            return None
        return "idempotent"
    return str(mode)


def _idempotency(
    task: Task, mode: str | None, node: TaskNode, where: str, problems: _Problems
) -> JSONObject | None:
    if mode is None:
        return None
    out: JSONObject = {"mode": IDEMPOTENCY_ENUM[mode]}
    key = task.idempotency_key
    if mode != "keyed":
        if key is not None:
            problems.add(where, "idempotency_key needs idempotency='keyed'")
        return out
    if not isinstance(key, str) or not key.strip():
        problems.add(where, "idempotency='keyed' needs an idempotency_key template")
        return out
    for name in PLACEHOLDER.findall(key):
        if name in ("run_id", "task_id"):
            continue
        if name == "item_index":
            if node.fan_out is None:
                problems.add(where, "{item_index} in idempotency_key only works on fan-out tasks")
            continue
        if name.startswith("input.") and name[len("input.") :] in node.inputs:
            continue
        problems.add(
            where,
            f"unknown placeholder {{{name}}} in idempotency_key; use {{run_id}}, "
            "{task_id}, {item_index} or {input.<name of a bound input>}",
        )
    if "{" in PLACEHOLDER.sub("", key) or "}" in PLACEHOLDER.sub("", key):
        problems.add(where, f"idempotency_key {key!r} has unbalanced braces")
    out["key"] = key
    return out


def _event_config(task: Task, config: JSONObject, where: str, problems: _Problems) -> None:
    """Check the name of an event task and add its accept_since to ``config``."""
    name = config.get("name")
    if not isinstance(name, str) or not EVENT_NAME.fullmatch(name):
        problems.add(where, f"event name {name!r} must match {EVENT_NAME.pattern}")
    since = task.accept_since
    if since is None:
        return
    if isinstance(since, bool) or not isinstance(since, timedelta | int | float):
        problems.add(where, "accept_since must be a timedelta or a number of seconds")
        return
    seconds = since.total_seconds() if isinstance(since, timedelta) else since
    if seconds == 0:
        return
    if seconds < 0:
        problems.add(where, "accept_since must not be negative")
        return
    nanos = _duration(since, where, "accept_since", problems)
    if nanos is None:
        return
    if nanos > MAX_ACCEPT_SINCE_NANOS:
        problems.add(where, "accept_since must be at most 20 days")
        return
    config["accept_since"] = format_duration(nanos)


def _config(task: Task, where: str, problems: _Problems) -> JSONObject | None:
    if task.config is None:
        return None
    config = _json_or_problem(task.config, f"{where} config", problems)
    if config is None:
        return None
    if not isinstance(config, dict):
        problems.add(where, "config must be a mapping")
        return None
    if task.kind == "event":
        _event_config(task, config, where, problems)
    return config or None


def _function(task: Task, where: str, problems: _Problems) -> str | None:
    fn = task.fn
    if fn is None:
        return None
    module = getattr(fn, "__module__", None)
    qualname = getattr(fn, "__qualname__", None)
    if not module or not qualname:
        problems.add(where, "task function has no module or name")
        return None
    if "<locals>" in qualname or "<lambda>" in qualname:
        problems.add(
            where,
            f"task function {qualname!r} must be defined at module level so workers can import it",
        )
    return f"{module}:{qualname}"


# ---- bindings ------------------------------------------------------------------


class _Compiler:
    def __init__(self, definition: Definition) -> None:
        self.definition = definition
        self.problems = _Problems()
        self.members = {id(node) for node in definition.nodes}
        self.outputs: dict[int, dict[str, JSONValue | None]] = {}
        self.implicit: list[EdgeDef] = []
        self.input_fields: set[str] | None = None

    def known(self, node: object, where: str, role: str) -> TaskNode | None:
        if isinstance(node, Task):
            self.problems.add(
                where,
                f"{role} {node.id!r} is a task, not a node: call it in the job body first",
            )
            return None
        if not isinstance(node, TaskNode):
            self.problems.add(where, f"{role} {node!r} is not a task node")
            return None
        if id(node) not in self.members:
            self.problems.add(
                where,
                f"unknown task {node.id!r}: it is not part of this job "
                "(it was created in another job body or build)",
            )
            return None
        return node

    def binding(self, value: object, target: TaskNode, where: str) -> JSONObject | None:
        if isinstance(value, JobInput):
            if not isinstance(value.field, str):
                self.problems.add(where, "job_input() takes a field name")
                return None
            fields = self.input_fields
            if fields is None:
                self.problems.add(
                    where, f"job_input({value.field!r}) needs the job to declare an input_schema"
                )
            elif value.field not in fields:
                self.problems.add(
                    where,
                    f"job_input({value.field!r}) is not a property of the input_schema "
                    f"(known: {', '.join(sorted(fields)) or 'none'})",
                )
            return {"jobInput": {"field": value.field}}
        if isinstance(value, OutputRef):
            source = self.known(value.node, where, "input source")
            if source is None:
                return None
            if source is target:
                self.problems.add(where, "a task cannot take its own output as input")
                return None
            declared = self.outputs.get(id(source), {})
            if value.output not in declared:
                self.problems.add(
                    where,
                    f"task {source.id!r} has no output {value.output!r} "
                    f"(declared: {', '.join(sorted(declared)) or 'none'})",
                )
            self.implicit.append(EdgeDef(source, target, None, explicit=False))
            return {"taskOutput": {"task": source.id, "output": value.output}}
        if isinstance(value, TaskNode | Task):
            name = value.id
            self.problems.add(
                where, f"pass {name}.output('<name>') to use the output of task {name!r}"
            )
            return None
        literal = _json_or_problem(value, where, self.problems)
        if literal is None and value is not None:
            return None
        return {"literal": literal}

    def inputs(self, node: TaskNode, where: str) -> tuple[JSONObject, JSONObject | None]:
        bindings: JSONObject = {}
        for name in sorted(node.inputs):
            bound = self.binding(node.inputs[name], node, f"{where} input {name!r}")
            if bound is not None:
                bindings[name] = bound
        fan_out = None
        if node.fan_out is not None:
            fan_out = self.fan_out(node, node.fan_out, where)
            if fan_out is not None:
                item: JSONObject = {}
                bindings[node.fan_out.item] = {"item": item}
        self.signature(node, where)
        return bindings, fan_out

    def fan_out(self, node: TaskNode, spec: FanOutDef, where: str) -> JSONObject | None:
        if node.task.kind == "approval":
            self.problems.add(where, "approval tasks cannot fan out")
            return None
        if node.task.kind == "event":
            self.problems.add(where, "an event task cannot fan out")
            return None
        if not isinstance(spec.item, str) or not spec.item.isidentifier():
            self.problems.add(where, f"map(item=...) must name a parameter, got {spec.item!r}")
            return None
        if spec.item in node.inputs:
            self.problems.add(
                where, f"input {spec.item!r} is the fan-out item and cannot also be bound"
            )
            return None
        if isinstance(spec.over, list | tuple):
            items = self.binding(list(spec.over), node, f"{where} fan-out")
        elif isinstance(spec.over, JobInput | OutputRef):
            items = self.binding(spec.over, node, f"{where} fan-out")
        else:
            self.problems.add(
                where,
                "map(over=...) must be a list, job_input(...) or node.output(...), "
                f"got {type(spec.over).__name__}",
            )
            return None
        max_parallel = spec.max_parallel
        out: JSONObject = {"itemInput": spec.item}
        if items is not None:
            out["items"] = items
        if _is_uint32(max_parallel):
            if max_parallel:
                out["maxParallel"] = max_parallel
        else:
            self.problems.add(
                where, f"max_parallel must be a whole number >= 0, got {max_parallel!r}"
            )
        return out

    def signature(self, node: TaskNode, where: str) -> None:
        fn = node.task.fn
        if fn is None:
            return
        try:
            parameters = inspect.signature(fn).parameters
        except (TypeError, ValueError):
            return
        bound = set(node.inputs)
        if node.fan_out is not None and isinstance(node.fan_out.item, str):
            bound.add(node.fan_out.item)
        accepts_any = any(p.kind is p.VAR_KEYWORD for p in parameters.values())
        for name in sorted(bound):
            param = parameters.get(name)
            if param is None:
                if not accepts_any:
                    self.problems.add(
                        where,
                        f"input {name!r} is not a parameter of {fn.__qualname__}"
                        f"({', '.join(parameters)})",
                    )
            elif param.kind is param.POSITIONAL_ONLY:
                self.problems.add(
                    where, f"parameter {name!r} is positional-only; it cannot be bound"
                )
            elif param.kind is param.VAR_POSITIONAL and not accepts_any:
                # Inputs are passed by keyword, which *args never receives.
                self.problems.add(
                    where,
                    f"parameter {name!r} is *{name}, which cannot take a keyword argument; "
                    "use a list parameter instead",
                )
        for name, param in parameters.items():
            if param.kind in (param.VAR_KEYWORD, param.VAR_POSITIONAL):
                continue
            if param.default is param.empty and name not in bound:
                self.problems.add(where, f"missing input {name!r} (required by {fn.__qualname__})")

    # ---- edges -----------------------------------------------------------------

    def condition(self, source: TaskNode, condition: ConditionDef, where: str) -> JSONObject | None:
        output = condition.output
        declared = self.outputs.get(id(source), {})
        if not isinstance(output, str) or output not in declared:
            self.problems.add(
                where,
                f"condition on unknown output {output!r} of task {source.id!r} "
                f"(declared: {', '.join(sorted(declared)) or 'none'})",
            )
            return None
        if source.fan_out is not None:
            self.problems.add(
                where,
                f"cannot branch on output {output!r} of fan-out task {source.id!r}: it is a list "
                "of per-item values; add a task that reduces it to one value",
            )
            return None
        operators = condition.operators
        if len(operators) != 1:
            given = ", ".join(operators) or "none"
            self.problems.add(
                where,
                "a condition needs exactly one of equals, not_equals, in_, is_true, is_false "
                f"(got: {given})",
            )
            return None
        ((op, value),) = operators.items()
        out: JSONObject = {"output": output, "op": CONDITION_ENUM[op]}
        types = _schema_types(declared[output])
        if op in ("is_true", "is_false"):
            if value is not True:
                self.problems.add(where, f"{op} takes True, got {value!r}")
                return None
            if types is not None and "boolean" not in types:
                self.problems.add(
                    where, f"{op} needs a boolean output, but {output!r} is {'/'.join(types)}"
                )
                return None
            return out
        operand = _json_or_problem(value, f"{where} condition value", self.problems)
        if operand is None and value is not None:
            return None
        if op == "in_":
            if not isinstance(operand, list) or not operand:
                self.problems.add(where, "in_ takes a non-empty list of values")
                return None
            candidates = operand
        else:
            candidates = [operand]
        for candidate in candidates:
            if isinstance(candidate, list | dict):
                self.problems.add(where, f"condition values must be scalars, got {candidate!r}")
                return None
            if types is not None and not _fits(candidate, types):
                self.problems.add(
                    where,
                    f"value {candidate!r} cannot match output {output!r} of type {'/'.join(types)}",
                )
                return None
        out["value"] = operand
        return out

    def edges(self) -> list[JSONObject]:
        groups: dict[tuple[str, str], list[tuple[EdgeDef, JSONObject | None]]] = {}
        for edge in self.definition.edges:
            where = "dependency"
            source = self.known(edge.source, where, "dependency")
            target = self.known(edge.target, where, "dependency")
            if source is None or target is None:
                continue
            where = f"edge {source.id} -> {target.id}"
            condition = None
            if edge.condition is not None:
                condition = self.condition(source, edge.condition, where)
                if condition is None:
                    continue
            groups.setdefault((source.id, target.id), []).append((edge, condition))
        for edge in self.implicit:
            assert isinstance(edge.source, TaskNode) and isinstance(edge.target, TaskNode)
            groups.setdefault((edge.source.id, edge.target.id), []).append((edge, None))
        result: list[JSONObject] = []
        for (source_id, target_id), entries in groups.items():
            where = f"edge {source_id} -> {target_id}"
            conditions = {canonicalize(c): c for _, c in entries if c is not None}
            explicit_plain = any(e.explicit and c is None for e, c in entries)
            if len(conditions) > 1:
                self.problems.add(where, "has more than one condition; keep one per pair of tasks")
                continue
            if conditions and explicit_plain:
                self.problems.add(where, "is declared both with and without a condition")
                continue
            edge_json: JSONObject = {"from": source_id, "to": target_id}
            if conditions:
                edge_json["condition"] = next(iter(conditions.values()))
            result.append(edge_json)
        result.sort(key=lambda e: (str(e["from"]), str(e["to"]), canonicalize(e)))
        return result


def _schema_types(schema: JSONValue | None) -> list[str] | None:
    if not isinstance(schema, dict):
        return None
    kind = schema.get("type")
    if isinstance(kind, str):
        return [kind]
    if isinstance(kind, list) and all(isinstance(k, str) for k in kind):
        return [str(k) for k in kind]
    return None


def _fits(value: JSONValue, types: Sequence[str]) -> bool:
    for kind in types:
        if kind == "null" and value is None:
            return True
        if kind == "boolean" and isinstance(value, bool):
            return True
        if kind == "string" and isinstance(value, str):
            return True
        if isinstance(value, bool):
            continue
        if kind == "integer" and (
            isinstance(value, int) or (isinstance(value, float) and value.is_integer())
        ):
            return True
        if kind == "number" and isinstance(value, int | float):
            return True
    return False


def _cycle(edges: Sequence[JSONObject], ids: Sequence[str]) -> list[str] | None:
    graph: dict[str, list[str]] = {i: [] for i in ids}
    for edge in edges:
        graph.setdefault(str(edge["from"]), []).append(str(edge["to"]))
    state: dict[str, int] = {}
    stack: list[str] = []

    def visit(node: str) -> list[str] | None:
        state[node] = 1
        stack.append(node)
        for nxt in sorted(graph.get(node, [])):
            if state.get(nxt) == 1:
                return [*stack[stack.index(nxt) :], nxt]
            if nxt not in state:
                found = visit(nxt)
                if found:
                    return found
        stack.pop()
        state[node] = 2
        return None

    for node in sorted(graph):
        if node not in state:
            found = visit(node)
            if found:
                return found
    return None


def compile_definition(definition: Definition) -> JSONObject:
    """Validate ``definition`` and return the spec document (without version)."""
    job = definition.job
    compiler = _Compiler(definition)
    problems = compiler.problems

    if not isinstance(job.name, str) or not JOB_NAME_PATTERN.match(job.name):
        problems.add("job", f"name {job.name!r} must match {JOB_NAME_PATTERN.pattern}")
    if not isinstance(job.description, str):
        problems.add("job", "description must be a string")
    schema = _input_schema(job.input_schema, problems)
    compiler.input_fields = _input_fields(schema)
    schedule = _schedule(job.schedule, problems)
    run_timeout = _duration(job.run_timeout, "job", "run_timeout", problems)
    if run_timeout is not None and run_timeout <= 0:
        problems.add("job", "run_timeout must be positive")
        run_timeout = None
    late_after: int | None = None
    if job.late_after is not None:
        try:
            late_after = duration_nanos(job.late_after)
        except ValueError as err:
            # Say what the API says for a late_after that is not positive.
            reason = "must be positive" if "greater than zero" in str(err) else str(err)
            problems.add("job", f"late_after {reason}")
    if late_after is not None and run_timeout is not None and late_after >= run_timeout:
        problems.add(
            "job",
            f"late_after ({short_duration(late_after)}) must be shorter than "
            f"run_timeout ({short_duration(run_timeout)})",
        )

    nodes = definition.nodes
    if not nodes:
        problems.add("job", "has no tasks; call at least one task in the job body")

    counts: dict[str, int] = {}
    for node in nodes:
        counts[node.id] = counts.get(node.id, 0) + 1
    for task_id, count in sorted(counts.items()):
        if not isinstance(task_id, str) or not ID_PATTERN.match(task_id):
            problems.add(f"task {task_id!r}", f"id must match {ID_PATTERN.pattern}")
        if count > 1:
            problems.add(
                f"task {task_id!r}",
                f"id is used {count} times; give each use its own id with {task_id}.with_id('...')",
            )

    for node in nodes:
        where = f"task {node.id!r}"
        task = node.task
        compiler.outputs[id(node)] = _outputs(task, where, problems)

    tasks: list[JSONObject] = []
    for node in nodes:
        task = node.task
        where = f"task {node.id!r}"
        if task.kind not in KINDS:
            problems.add(where, f"kind {task.kind!r} is not one of {', '.join(KINDS)}")
            continue
        doc: JSONObject = {"id": node.id, "kind": KIND_ENUM[str(task.kind)]}
        function = _function(task, where, problems)
        if function is not None:
            doc["function"] = function
        elif task.kind not in ("approval", "event"):
            problems.add(where, f"{task.kind} tasks need a function")
        bindings, fan_out = compiler.inputs(node, where)
        if bindings:
            doc["inputs"] = bindings
        if fan_out is not None:
            doc["fanOut"] = fan_out
        mode = _idempotency_mode(task, where, problems)
        retry = _retry(task, mode, where, problems)
        if retry is not None:
            doc["retry"] = retry
        timeouts = _timeouts(task, where, problems)
        if timeouts is not None:
            doc["timeouts"] = timeouts
        idempotency = _idempotency(task, mode, node, where, problems)
        if idempotency is not None:
            doc["idempotency"] = idempotency
        declared = compiler.outputs[id(node)]
        if declared:
            outputs: list[JSONValue] = []
            for name in sorted(declared):
                entry: JSONObject = {"name": name}
                if declared[name] is not None:
                    entry["schema"] = declared[name]
                outputs.append(entry)
            doc["outputs"] = outputs
        config = _config(task, where, problems)
        if config is not None:
            doc["config"] = config
        if not isinstance(task.optional, bool):
            problems.add(where, "optional must be True or False")
        elif task.optional:
            if task.kind == "approval":
                problems.add(where, "approval tasks cannot be optional")
            if task.kind == "event":
                problems.add(where, "event tasks cannot be optional")
            doc["optional"] = True
        tasks.append(doc)

    edges = compiler.edges()
    if not any(count > 1 for count in counts.values()):
        cycle = _cycle(edges, [node.id for node in nodes])
        if cycle:
            problems.add("job", f"has a cycle: {' -> '.join(cycle)}")

    if problems.items:
        raise SpecError(problems.items, job=job.name if isinstance(job.name, str) else None)

    document: JSONObject = {"specFormat": SPEC_FORMAT, "name": job.name}
    if isinstance(job.description, str) and job.description:
        document["description"] = job.description
    if schema is not None:
        document["inputSchema"] = schema
    if schedule is not None:
        document["schedule"] = schedule
    if run_timeout is not None:
        document["runTimeout"] = format_duration(run_timeout)
    if late_after is not None:
        document["lateAfter"] = format_duration(late_after)
    tasks.sort(key=lambda t: str(t["id"]))
    document["tasks"] = list(tasks)
    if edges:
        document["edges"] = list(edges)
    return document
