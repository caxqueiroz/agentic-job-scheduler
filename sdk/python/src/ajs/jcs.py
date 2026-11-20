"""RFC 8785 JSON Canonicalization Scheme (JCS).

The job spec version is a hash of these bytes, and the Go service computes
the same bytes (internal/jobspec), so the rules here must match it exactly:

- objects: keys sorted by UTF-16 code units, no whitespace;
- strings: only ``"``, ``\\`` and U+0000..U+001F are escaped;
- numbers: IEEE doubles written as ECMAScript ``Number.prototype.toString``
  does, from the shortest round-trip digits.
"""

from __future__ import annotations

import json
import math
from collections.abc import Mapping, Sequence

from ajs.errors import SpecError

#: Largest integer every JSON implementation reads back exactly (2**53).
MAX_SAFE_INTEGER = 2**53

type JSONValue = None | bool | int | float | str | Sequence[JSONValue] | Mapping[str, JSONValue]


def canonicalize(value: JSONValue) -> str:
    """Return the canonical JSON text of ``value``."""
    parts: list[str] = []
    _write(value, parts)
    return "".join(parts)


def canonical_bytes(value: JSONValue) -> bytes:
    """Return the canonical JSON of ``value`` as UTF-8 bytes."""
    return canonicalize(value).encode("utf-8")


def format_number(number: int | float) -> str:
    """Format a number as ECMAScript ``Number.prototype.toString`` does."""
    if isinstance(number, bool):
        raise SpecError([f"{number!r} is a boolean, not a number"])
    if isinstance(number, int) and abs(number) > MAX_SAFE_INTEGER:
        raise SpecError([f"integer {number} is larger than 2**53 and cannot be stored exactly"])
    value = float(number)
    if not math.isfinite(value):
        raise SpecError([f"{number!r} is not a finite number"])
    if value == 0:
        return "0"
    sign = "-" if value < 0 else ""
    digits, point = _shortest_digits(abs(value))
    k = len(digits)
    if k <= point <= 21:
        return sign + digits + "0" * (point - k)
    if 0 < point <= 21:
        return sign + digits[:point] + "." + digits[point:]
    if -6 < point <= 0:
        return sign + "0." + "0" * (-point) + digits
    exponent = point - 1
    exp_text = ("+" if exponent >= 0 else "-") + str(abs(exponent))
    mantissa = digits if k == 1 else digits[0] + "." + digits[1:]
    return sign + mantissa + "e" + exp_text


def _shortest_digits(value: float) -> tuple[str, int]:
    """Return (digits, point) with value == 0.<digits> * 10**point.

    ``repr`` gives the shortest digit string that round-trips.
    """
    text = repr(value)
    mantissa, _, exp = text.partition("e")
    exponent = int(exp) if exp else 0
    integer, _, fraction = mantissa.partition(".")
    digits = integer + fraction
    point = len(integer) + exponent
    stripped = digits.lstrip("0")
    point -= len(digits) - len(stripped)
    return stripped.rstrip("0"), point


def _utf16_key(key: str) -> bytes:
    return key.encode("utf-16-be", errors="surrogatepass")


def _write_string(text: str, parts: list[str]) -> None:
    try:
        text.encode("utf-8")
    except UnicodeEncodeError as err:
        raise SpecError([f"string {text!r} is not valid Unicode (lone surrogate)"]) from err
    # json.dumps with ensure_ascii=False escapes exactly what JCS escapes.
    parts.append(json.dumps(text, ensure_ascii=False))


def _write(value: JSONValue, parts: list[str]) -> None:
    if value is None:
        parts.append("null")
    elif value is True:
        parts.append("true")
    elif value is False:
        parts.append("false")
    elif isinstance(value, int | float):
        parts.append(format_number(value))
    elif isinstance(value, str):
        _write_string(value, parts)
    elif isinstance(value, Mapping):
        for key in value:
            if not isinstance(key, str):
                raise SpecError([f"object key {key!r} is not a string"])
        parts.append("{")
        for i, key in enumerate(sorted(value, key=_utf16_key)):
            if i:
                parts.append(",")
            _write_string(key, parts)
            parts.append(":")
            _write(value[key], parts)
        parts.append("}")
    elif isinstance(value, Sequence) and not isinstance(value, bytes | bytearray):
        parts.append("[")
        for i, item in enumerate(value):
            if i:
                parts.append(",")
            _write(item, parts)
        parts.append("]")
    else:
        raise SpecError([f"{value!r} of type {type(value).__name__} is not a JSON value"])
