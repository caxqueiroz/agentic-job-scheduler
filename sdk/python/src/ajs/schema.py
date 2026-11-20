"""A small JSON Schema validator for structured model output and tool arguments.

It covers the keywords job authors use for outputs and arguments: ``type``,
``enum``, ``const``, ``properties``, ``required``, ``additionalProperties``,
``items``, ``minItems``, ``maxItems``, ``minLength``, ``maxLength``,
``pattern``, ``minimum``, ``maximum``, ``exclusiveMinimum``,
``exclusiveMaximum``, ``allOf``, ``anyOf`` and ``oneOf``. Other keywords are
ignored.

Errors name only the JSON pointer of the failing value and the keyword that
failed (``/summary: type``), never the value itself: model output and tool
arguments may hold data that must not reach logs.
"""

from __future__ import annotations

import re
from collections.abc import Mapping, Sequence
from typing import Any, Final

_TYPES: Final = ("string", "number", "integer", "boolean", "object", "array", "null")
MAX_ERRORS: Final = 20


def _is_type(value: object, name: str) -> bool:
    if name == "string":
        return isinstance(value, str)
    if name == "boolean":
        return isinstance(value, bool)
    if name == "integer":
        return (isinstance(value, int) and not isinstance(value, bool)) or (
            isinstance(value, float) and value.is_integer()
        )
    if name == "number":
        return isinstance(value, int | float) and not isinstance(value, bool)
    if name == "object":
        return isinstance(value, Mapping)
    if name == "array":
        return isinstance(value, list | tuple)
    if name == "null":
        return value is None
    return False


def _pointer(path: Sequence[str | int]) -> str:
    if not path:
        return "/"
    return "".join("/" + str(p).replace("~", "~0").replace("/", "~1") for p in path)


def _equal(a: object, b: object) -> bool:
    # JSON equality: true is not 1.
    if isinstance(a, bool) or isinstance(b, bool):
        return type(a) is type(b) and a == b
    return a == b


def validate(instance: object, schema: Mapping[str, Any] | bool) -> list[str]:
    """Return the validation errors of ``instance``, at most ``MAX_ERRORS``."""
    errors: list[str] = []
    _check(instance, schema, [], errors)
    return errors[:MAX_ERRORS]


def _check(value: object, schema: object, path: list[str | int], errors: list[str]) -> None:
    if len(errors) >= MAX_ERRORS:
        return
    if schema is True or schema is None:
        return
    if schema is False:
        errors.append(f"{_pointer(path)}: false")
        return
    if not isinstance(schema, Mapping):
        return
    where = _pointer(path)

    t = schema.get("type")
    if t is not None:
        names = [t] if isinstance(t, str) else list(t) if isinstance(t, list) else []
        if names and not any(n in _TYPES and _is_type(value, n) for n in names):
            errors.append(f"{where}: type")
            return
    if "enum" in schema and isinstance(schema["enum"], list):
        if not any(_equal(value, e) for e in schema["enum"]):
            errors.append(f"{where}: enum")
    if "const" in schema and not _equal(value, schema["const"]):
        errors.append(f"{where}: const")

    if isinstance(value, str):
        _check_string(value, schema, where, errors)
    if isinstance(value, int | float) and not isinstance(value, bool):
        _check_number(value, schema, where, errors)
    if isinstance(value, Mapping):
        _check_object(value, schema, path, errors)
    if isinstance(value, list | tuple):
        _check_array(value, schema, path, errors)
    _check_combinators(value, schema, path, errors)


def _check_string(value: str, schema: Mapping[str, Any], where: str, errors: list[str]) -> None:
    if isinstance(schema.get("minLength"), int) and len(value) < schema["minLength"]:
        errors.append(f"{where}: minLength")
    if isinstance(schema.get("maxLength"), int) and len(value) > schema["maxLength"]:
        errors.append(f"{where}: maxLength")
    pattern = schema.get("pattern")
    if isinstance(pattern, str):
        try:
            if re.search(pattern, value) is None:
                errors.append(f"{where}: pattern")
        except re.error:
            errors.append(f"{where}: pattern")


def _check_number(value: float, schema: Mapping[str, Any], where: str, errors: list[str]) -> None:
    for key, bad in (
        ("minimum", lambda v, b: v < b),
        ("maximum", lambda v, b: v > b),
        ("exclusiveMinimum", lambda v, b: v <= b),
        ("exclusiveMaximum", lambda v, b: v >= b),
    ):
        bound = schema.get(key)
        if isinstance(bound, int | float) and not isinstance(bound, bool) and bad(value, bound):
            errors.append(f"{where}: {key}")


def _check_object(
    value: Mapping[Any, Any], schema: Mapping[str, Any], path: list[str | int], errors: list[str]
) -> None:
    where = _pointer(path)
    required = schema.get("required")
    if isinstance(required, list):
        for name in required:
            if isinstance(name, str) and name not in value:
                errors.append(f"{_pointer([*path, name])}: required")
    props = schema.get("properties")
    props = props if isinstance(props, Mapping) else {}
    extra = schema.get("additionalProperties", True)
    for key, item in value.items():
        if key in props:
            _check(item, props[key], [*path, key], errors)
        elif extra is False:
            errors.append(f"{where}: additionalProperties")
        elif isinstance(extra, Mapping):
            _check(item, extra, [*path, key], errors)


def _check_array(
    value: Sequence[Any], schema: Mapping[str, Any], path: list[str | int], errors: list[str]
) -> None:
    where = _pointer(path)
    if isinstance(schema.get("minItems"), int) and len(value) < schema["minItems"]:
        errors.append(f"{where}: minItems")
    if isinstance(schema.get("maxItems"), int) and len(value) > schema["maxItems"]:
        errors.append(f"{where}: maxItems")
    items = schema.get("items")
    if isinstance(items, Mapping | bool):
        for i, item in enumerate(value):
            _check(item, items, [*path, i], errors)


def _check_combinators(
    value: object, schema: Mapping[str, Any], path: list[str | int], errors: list[str]
) -> None:
    where = _pointer(path)
    for sub in schema.get("allOf") or []:
        _check(value, sub, path, errors)
    any_of = schema.get("anyOf")
    if isinstance(any_of, list) and any_of and not any(not validate_at(value, s) for s in any_of):
        errors.append(f"{where}: anyOf")
    one_of = schema.get("oneOf")
    if isinstance(one_of, list) and one_of:
        matches = sum(1 for s in one_of if not validate_at(value, s))
        if matches != 1:
            errors.append(f"{where}: oneOf")


def validate_at(value: object, schema: object) -> list[str]:
    errors: list[str] = []
    _check(value, schema, [], errors)
    return errors
