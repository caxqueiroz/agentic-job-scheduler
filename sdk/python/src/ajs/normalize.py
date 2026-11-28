"""Normalise a proto3 JSON job spec the way Go's protojson round trip does.

The version hash must not depend on how a spec was spelled. The Go service
decodes a spec and re-marshals it before hashing (internal/jobspec), which
drops default values, writes enums as names, field names in lowerCamelCase
and durations in protojson's own form. This module does the same to a JSON
document, so ``compute_version`` gives Go's answer for any spec Go accepts,
not only for specs the SDK built.

Contents of ``google.protobuf.Struct`` and ``Value`` fields (schemas, config,
literals, condition values) are data, and are kept as they are.
"""

from __future__ import annotations

import math
import re
from collections.abc import Mapping
from decimal import Decimal, InvalidOperation
from typing import Final

from ajs.errors import SpecError
from ajs.jcs import JSONValue

# Field kinds.
SCALAR: Final = "scalar"  # string fields
UINT32: Final = "uint32"
DOUBLE: Final = "double"
ENUM: Final = "enum"
DURATION: Final = "duration"
STRUCT: Final = "struct"
VALUE: Final = "value"
MESSAGE: Final = "message"
REPEATED: Final = "repeated"
MAP: Final = "map"

ENUMS: Final[Mapping[str, tuple[str, ...]]] = {
    "TaskKind": (
        "TASK_KIND_UNSPECIFIED",
        "TASK_KIND_PYTHON",
        "TASK_KIND_LLM",
        "TASK_KIND_TOOL",
        "TASK_KIND_APPROVAL",
        "TASK_KIND_EVENT",
    ),
    "IdempotencyMode": (
        "IDEMPOTENCY_MODE_UNSPECIFIED",
        "IDEMPOTENCY_MODE_IDEMPOTENT",
        "IDEMPOTENCY_MODE_NOT_IDEMPOTENT",
        "IDEMPOTENCY_MODE_KEYED",
    ),
    "OverlapPolicy": (
        "OVERLAP_POLICY_UNSPECIFIED",
        "OVERLAP_POLICY_SKIP",
        "OVERLAP_POLICY_BUFFER_ONE",
        "OVERLAP_POLICY_ALLOW_ALL",
    ),
    "ConditionOp": (
        "CONDITION_OP_UNSPECIFIED",
        "CONDITION_OP_EQUALS",
        "CONDITION_OP_NOT_EQUALS",
        "CONDITION_OP_IN",
        "CONDITION_OP_IS_TRUE",
        "CONDITION_OP_IS_FALSE",
    ),
}

#: message -> proto field name -> (kind, type of the element for message/enum fields).
#: Mirrors proto/ajs/v1/jobspec.proto.
MESSAGES: Final[Mapping[str, Mapping[str, tuple[str, str]]]] = {
    "JobSpec": {
        "spec_format": (UINT32, ""),
        "name": (SCALAR, ""),
        "description": (SCALAR, ""),
        "input_schema": (STRUCT, ""),
        "schedule": (MESSAGE, "Schedule"),
        "tasks": (REPEATED, "TaskSpec"),
        "edges": (REPEATED, "Edge"),
        "version": (SCALAR, ""),
        "run_timeout": (DURATION, ""),
        "late_after": (DURATION, ""),
    },
    "Schedule": {
        "cron": (SCALAR, ""),
        "timezone": (SCALAR, ""),
        "overlap": (ENUM, "OverlapPolicy"),
    },
    "TaskSpec": {
        "id": (SCALAR, ""),
        "kind": (ENUM, "TaskKind"),
        "function": (SCALAR, ""),
        "inputs": (MAP, "InputBinding"),
        "fan_out": (MESSAGE, "FanOut"),
        "retry": (MESSAGE, "RetryPolicy"),
        "timeouts": (MESSAGE, "Timeouts"),
        "idempotency": (MESSAGE, "Idempotency"),
        "outputs": (REPEATED, "TaskOutput"),
        "config": (STRUCT, ""),
        # A bool: SCALAR drops the default (false) like protojson does.
        "optional": (SCALAR, ""),
    },
    "InputBinding": {
        "job_input": (MESSAGE, "JobInputRef"),
        "literal": (VALUE, ""),
        "task_output": (MESSAGE, "TaskOutputRef"),
        "item": (MESSAGE, "FanOutItem"),
    },
    "JobInputRef": {"field": (SCALAR, "")},
    "TaskOutputRef": {"task": (SCALAR, ""), "output": (SCALAR, "")},
    "FanOutItem": {},
    "FanOut": {
        "items": (MESSAGE, "InputBinding"),
        "item_input": (SCALAR, ""),
        "max_parallel": (UINT32, ""),
    },
    "RetryPolicy": {
        "maximum_attempts": (UINT32, ""),
        "initial_interval": (DURATION, ""),
        "backoff_coefficient": (DOUBLE, ""),
        "maximum_interval": (DURATION, ""),
        "non_retryable_errors": (REPEATED, ""),
    },
    "Timeouts": {
        "start_to_close": (DURATION, ""),
        "heartbeat": (DURATION, ""),
        "approval_wait": (DURATION, ""),
        "event_wait": (DURATION, ""),
    },
    "Idempotency": {"mode": (ENUM, "IdempotencyMode"), "key": (SCALAR, "")},
    "TaskOutput": {"name": (SCALAR, ""), "schema": (STRUCT, "")},
    "Edge": {"from": (SCALAR, ""), "to": (SCALAR, ""), "condition": (MESSAGE, "Condition")},
    "Condition": {
        "output": (SCALAR, ""),
        "op": (ENUM, "ConditionOp"),
        "value": (VALUE, ""),
    },
}

DURATION_PATTERN: Final = re.compile(r"^(-)?(\d+)(?:\.(\d{1,9}))?s$")
NANOS_PER_SECOND: Final = 10**9


def json_name(proto_name: str) -> str:
    """Return the proto3 JSON (lowerCamelCase) name of a field."""
    head, *rest = proto_name.split("_")
    return head + "".join(part[:1].upper() + part[1:] for part in rest)


def format_duration(nanos: int) -> str:
    """Format nanoseconds as protojson formats a google.protobuf.Duration."""
    sign = "-" if nanos < 0 else ""
    seconds, rest = divmod(abs(nanos), NANOS_PER_SECOND)
    text = f"{seconds}.{rest:09d}"
    text = text.removesuffix("000").removesuffix("000").removesuffix(".000")
    return sign + text + "s"


def _duration(value: JSONValue) -> JSONValue:
    if not isinstance(value, str):
        return value
    match = DURATION_PATTERN.match(value)
    if match is None:
        return value
    sign, seconds, fraction = match.groups()
    nanos = int(seconds) * NANOS_PER_SECOND + int(Decimal("0." + (fraction or "0")) * 10**9)
    return format_duration(-nanos if sign else nanos)


def _is_default(value: JSONValue) -> bool:
    if isinstance(value, bool):
        return value is False
    if isinstance(value, float):
        # Go keeps -0.0: only +0.0 is a proto3 default.
        return value == 0 and math.copysign(1.0, value) > 0
    if isinstance(value, int):
        return value == 0
    return value == "" or value is None


def _uint32(value: JSONValue) -> JSONValue:
    """Return an integer field's value as protojson reads it.

    protojson accepts a JSON number or a quoted number, including forms such
    as "4.0" or "4e0" when the value is a whole number.
    """
    if isinstance(value, bool):
        return value
    text = value.strip() if isinstance(value, str) else value
    if isinstance(text, str):
        try:
            number = Decimal(text)
        except InvalidOperation:
            return value
    elif isinstance(text, int | float) and math.isfinite(text):
        number = Decimal(text)
    else:
        return value
    if number.is_finite() and number == number.to_integral_value():
        return int(number)
    return value


def _double(value: JSONValue) -> JSONValue:
    """Return a floating-point field's value as protojson reads it.

    protojson accepts a JSON number or a quoted number ("2.5", "1e3"). The
    quoted forms "NaN" and "Infinity" stay strings, so hashing refuses them.
    """
    if isinstance(value, bool):
        return value
    if isinstance(value, int | float):
        return float(value)
    if isinstance(value, str):
        try:
            number = float(value)
        except ValueError:
            return value
        if math.isfinite(number):
            return number
    return value


def _enum(value: JSONValue, enum: str) -> JSONValue | None:
    names = ENUMS[enum]
    if isinstance(value, int) and not isinstance(value, bool) and 0 <= value < len(names):
        value = names[value]
    if value == names[0]:
        return None
    return value


def _field(value: JSONValue, kind: str, element: str) -> tuple[bool, JSONValue]:
    """Return (keep, normalised value) for one field."""
    if kind == VALUE:
        # A Value holds JSON null as a value; it is not unset.
        return True, value
    if value is None:
        return False, None
    if kind == SCALAR:
        return not _is_default(value), value
    if kind == UINT32:
        number = _uint32(value)
        return not _is_default(number), number
    if kind == DOUBLE:
        number = _double(value)
        return not _is_default(number), number
    if kind == ENUM:
        name = _enum(value, element)
        return name is not None, name
    if kind == DURATION:
        return True, _duration(value)
    if kind in (STRUCT, MESSAGE):
        if kind == MESSAGE and isinstance(value, Mapping):
            return True, normalize_message(value, element)
        return True, value
    if kind == REPEATED:
        if not isinstance(value, list):
            return True, value
        if not value:
            return False, value
        if element:
            return True, [
                normalize_message(item, element) if isinstance(item, Mapping) else item
                for item in value
            ]
        return True, list(value)
    if kind == MAP:
        if not isinstance(value, Mapping):
            return True, value
        if not value:
            return False, value
        return True, {
            key: normalize_message(item, element) if isinstance(item, Mapping) else item
            for key, item in value.items()
        }
    raise SpecError([f"unknown field kind {kind!r}"])  # pragma: no cover - table is static


def normalize_message(document: Mapping[str, JSONValue], message: str) -> dict[str, JSONValue]:
    """Return ``document`` (a proto3 JSON object of ``message``) in protojson's output form."""
    fields = MESSAGES[message]
    by_json = {json_name(name): name for name in fields}
    out: dict[str, JSONValue] = {}
    for key, value in document.items():
        proto_name = key if key in fields else by_json.get(key)
        if proto_name is None:
            # Unknown fields are kept, so they still change the hash; Go
            # refuses such a spec when it decodes it.
            out[key] = value
            continue
        kind, element = fields[proto_name]
        keep, normalised = _field(value, kind, element)
        if keep:
            out[json_name(proto_name)] = normalised
    return out


def normalize_spec(document: Mapping[str, JSONValue]) -> dict[str, JSONValue]:
    """Return a JobSpec document in protojson's output form."""
    return normalize_message(document, "JobSpec")
