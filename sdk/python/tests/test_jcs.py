"""RFC 8785 canonical JSON: the bytes the version hash is computed over."""

import json
from pathlib import Path

import pytest

from ajs.errors import SpecError
from ajs.jcs import canonicalize, format_number

VECTORS = Path(__file__).resolve().parents[3] / "testdata" / "jobspec" / "jcs_vectors.json"


def load_vectors() -> list[dict[str, object]]:
    data = json.loads(VECTORS.read_text(encoding="utf-8"))
    assert isinstance(data, list)
    return data


@pytest.mark.parametrize("vector", load_vectors(), ids=lambda v: str(v["name"]))
def test_shared_vectors(vector: dict[str, object]) -> None:
    # The Go tests (internal/jobspec) check the same vectors.
    assert canonicalize(vector["input"]) == vector["canonical"]  # type: ignore[arg-type]


@pytest.mark.parametrize(
    ("number", "text"),
    [
        (0, "0"),
        (-0.0, "0"),
        (1.0, "1"),
        (123.0, "123"),
        (0.1, "0.1"),
        (0.001, "0.001"),
        (1e16, "10000000000000000"),
        (1e20, "100000000000000000000"),
        (1e21, "1e+21"),
        (1.5e21, "1.5e+21"),
        (1e-6, "0.000001"),
        (1e-7, "1e-7"),
        (-2.5e-8, "-2.5e-8"),
        (2**53, "9007199254740992"),
        (-(2**53), "-9007199254740992"),
    ],
)
def test_format_number(number: float, text: str) -> None:
    assert format_number(number) == text


@pytest.mark.parametrize(
    ("value", "message"),
    [
        (float("nan"), "not a finite number"),
        (float("inf"), "not a finite number"),
        (2**53 + 1, "larger than 2**53"),
        ({1: "a"}, "object key 1 is not a string"),
        ("\ud800", "lone surrogate"),
        (b"bytes", "not a JSON value"),
        ({1, 2}, "not a JSON value"),
    ],
)
def test_rejects_values_that_cannot_hash_the_same_everywhere(value: object, message: str) -> None:
    with pytest.raises(SpecError) as info:
        canonicalize(value)  # type: ignore[arg-type]
    assert message in str(info.value)


def test_keys_sort_by_utf16_code_units_not_code_points() -> None:
    # U+1F600 is D83D DE00 in UTF-16, so it sorts before U+FB33.
    assert canonicalize({"\ufb33": 1, "\U0001f600": 2}) == '{"\U0001f600":2,"\ufb33":1}'


def test_tuples_are_arrays() -> None:
    assert canonicalize({"a": (1, 2)}) == '{"a":[1,2]}'
