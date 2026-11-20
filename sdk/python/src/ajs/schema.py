"""A small JSON Schema validator for structured model output and tool arguments.

It enforces the keywords job authors use for outputs and arguments: ``type``,
``enum``, ``const``, ``properties``, ``required``, ``additionalProperties``,
``minProperties``, ``maxProperties``, ``items``, ``minItems``, ``maxItems``,
``uniqueItems``, ``minLength``, ``maxLength``, ``pattern``, ``minimum``,
``maximum``, ``exclusiveMinimum``, ``exclusiveMaximum``, ``multipleOf``,
``allOf``, ``anyOf``, ``oneOf`` and ``not``. Annotations (``title``,
``description``, ``default``, ``examples``, ``format``, ``$schema``,
``$id``, ``$comment``, ``deprecated``, ``readOnly``, ``writeOnly``) are
accepted and not checked.

Any other keyword, ``$ref`` included, makes the schema unsupported:
:func:`validate` raises :class:`~ajs.errors.AgentConfigError` rather than
silently accept values the schema would reject. Use :func:`unsupported` to
check a schema up front.

Errors name only the JSON pointer of the failing value and the keyword that
failed (``/summary: type``), never the value itself: model output and tool
arguments may hold data that must not reach logs. Pointers name only
property names the schema declares; an object key that comes from the data
(one matched by ``additionalProperties``) is shown as ``*``.
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping, Sequence
from decimal import Decimal, InvalidOperation
from typing import Any, Final

from .errors import AgentConfigError

_TYPES: Final = ("string", "number", "integer", "boolean", "object", "array", "null")
MAX_ERRORS: Final = 20
#: Stands for an object key taken from the data in error pointers. Only
#: property names declared by the schema appear as they are.
REDACTED_KEY: Final = "*"

#: Keywords this validator enforces.
_ENFORCED_NAMES: Final = (
    "type enum const properties required additionalProperties minProperties maxProperties "
    "items minItems maxItems uniqueItems minLength maxLength pattern minimum maximum "
    "exclusiveMinimum exclusiveMaximum multipleOf allOf anyOf oneOf not"
)
_ANNOTATION_NAMES: Final = (
    "title description default examples format $schema $id $comment deprecated readOnly writeOnly"
)
ENFORCED: Final = frozenset(_ENFORCED_NAMES.split())
#: Keywords that only annotate and need no check.
ANNOTATIONS: Final = frozenset(_ANNOTATION_NAMES.split())


def unsupported(schema: object, path: str = "#") -> list[str]:
    """Return the locations of keywords :func:`validate` cannot enforce,
    for example ``["#/properties/a: $ref"]``. Empty means fully supported."""
    out: list[str] = []
    if isinstance(schema, bool) or schema is None:
        return out
    if not isinstance(schema, Mapping):
        return [f"{path}: not a schema"]
    for key, sub in schema.items():
        if key not in ENFORCED and key not in ANNOTATIONS:
            out.append(f"{path}: {key}")
            continue
        if key in ("properties",) and isinstance(sub, Mapping):
            for name, s in sub.items():
                out += unsupported(s, f"{path}/properties/{name}")
        elif key in ("items", "additionalProperties", "not") and isinstance(sub, Mapping | bool):
            out += unsupported(sub, f"{path}/{key}")
        elif key in ("allOf", "anyOf", "oneOf") and isinstance(sub, list):
            for i, s in enumerate(sub):
                out += unsupported(s, f"{path}/{key}/{i}")
    return out


def check_supported(schema: object, source: str = "schema") -> None:
    """Raise :class:`~ajs.errors.AgentConfigError` if ``schema`` uses
    keywords this validator cannot enforce."""
    problems = unsupported(schema)
    if problems:
        raise AgentConfigError(
            source, "the JSON Schema uses unsupported keywords: " + ", ".join(problems[:10])
        )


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


def _canonical(value: object) -> str:
    """A key for JSON equality: 1 and 1.0 are equal, true and 1 are not."""

    def norm(v: object) -> object:
        if isinstance(v, bool) or v is None or isinstance(v, str):
            return v
        if isinstance(v, int | float):
            return float(v)
        if isinstance(v, Mapping):
            return {str(k): norm(x) for k, x in v.items()}
        if isinstance(v, list | tuple):
            return [norm(x) for x in v]
        return repr(v)

    return json.dumps(norm(value), sort_keys=True)


def _equal(a: object, b: object) -> bool:
    """JSON equality at every depth: true is not 1, 1 equals 1.0, objects
    compare by keys and values, arrays element by element."""
    if isinstance(a, bool) or isinstance(b, bool):
        return isinstance(a, bool) and isinstance(b, bool) and a == b
    if isinstance(a, int | float) and isinstance(b, int | float):
        return a == b
    if isinstance(a, Mapping) and isinstance(b, Mapping):
        return a.keys() == b.keys() and all(_equal(a[k], b[k]) for k in a)
    if isinstance(a, list | tuple) and isinstance(b, list | tuple):
        return len(a) == len(b) and all(_equal(x, y) for x, y in zip(a, b, strict=True))
    if isinstance(a, Mapping | list | tuple | int | float) or isinstance(
        b, Mapping | list | tuple | int | float
    ):
        return False
    return a == b


def validate(instance: object, schema: Mapping[str, Any] | bool) -> list[str]:
    """Return the validation errors of ``instance``, at most ``MAX_ERRORS``.

    Raises :class:`~ajs.errors.AgentConfigError` when the schema uses a
    keyword that is not enforced.
    """
    check_supported(schema)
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
    enum = schema.get("enum")
    if isinstance(enum, list) and not any(_equal(value, e) for e in enum):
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
    for key in ("minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"):
        bound = schema.get(key)
        if not isinstance(bound, int | float) or isinstance(bound, bool):
            continue
        broken = {
            "minimum": value < bound,
            "maximum": value > bound,
            "exclusiveMinimum": value <= bound,
            "exclusiveMaximum": value >= bound,
        }[key]
        if broken:
            errors.append(f"{where}: {key}")
    step = schema.get("multipleOf")
    if isinstance(step, int | float) and not isinstance(step, bool) and step > 0:
        # Decimal arithmetic, so 0.3 is a multiple of 0.1.
        try:
            if Decimal(str(value)) % Decimal(str(step)) != 0:
                errors.append(f"{where}: multipleOf")
        except InvalidOperation:
            errors.append(f"{where}: multipleOf")


def _check_object(
    value: Mapping[Any, Any], schema: Mapping[str, Any], path: list[str | int], errors: list[str]
) -> None:
    where = _pointer(path)
    if isinstance(schema.get("minProperties"), int) and len(value) < schema["minProperties"]:
        errors.append(f"{where}: minProperties")
    if isinstance(schema.get("maxProperties"), int) and len(value) > schema["maxProperties"]:
        errors.append(f"{where}: maxProperties")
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
            # The key comes from the data, not the schema, and may itself be
            # secret: errors show it as "*".
            _check(item, extra, [*path, REDACTED_KEY], errors)


def _check_array(
    value: Sequence[Any], schema: Mapping[str, Any], path: list[str | int], errors: list[str]
) -> None:
    where = _pointer(path)
    if isinstance(schema.get("minItems"), int) and len(value) < schema["minItems"]:
        errors.append(f"{where}: minItems")
    if isinstance(schema.get("maxItems"), int) and len(value) > schema["maxItems"]:
        errors.append(f"{where}: maxItems")
    if schema.get("uniqueItems") is True:
        seen = [_canonical(v) for v in value]
        if len(set(seen)) != len(seen):
            errors.append(f"{where}: uniqueItems")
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
    if "not" in schema and not validate_at(value, schema["not"]):
        errors.append(f"{where}: not")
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
