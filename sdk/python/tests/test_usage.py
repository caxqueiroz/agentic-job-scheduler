"""Exact prices, the usage ledger and the schema validator."""

from __future__ import annotations

import json
import tempfile
from pathlib import Path

import pytest

from ajs.errors import AgentConfigError
from ajs.schema import unsupported, validate
from ajs.usage import Price, PriceTable, UsageLedger, parse_price


@pytest.mark.parametrize(
    ("text", "pusd"),
    [
        ("3.00", 3_000_000),
        ("15", 15_000_000),
        ("0.0375", 37_500),
        ("0.15", 150_000),
        ("0.000001", 1),
        ("0", 0),
        (" 1.5 ", 1_500_000),
    ],
)
def test_parse_price(text: str, pusd: int) -> None:
    assert parse_price(text) == pusd


@pytest.mark.parametrize("bad", ["0.0000001", "-1", "abc", "NaN", "Infinity", 3, None, ""])
def test_parse_price_rejects(bad: object) -> None:
    with pytest.raises(AgentConfigError):
        parse_price(bad)


def test_price_table_and_cost_totals() -> None:
    table = PriceTable.from_mapping({"fast": {"input": "0.0375", "output": "0.15"}})
    price = table.get("fast")
    assert price == Price(37_500, 150_000)
    assert table.get("other") is None

    ledger = UsageLedger()
    assert not ledger and ledger.to_dict() is None
    ledger.record("stub", "fast", 1000, 200, price)
    ledger.record("stub", "fast", 1, 1, price)
    usage = ledger.to_dict()
    assert usage is not None
    # 1000*37500 + 200*150000 + 37500 + 150000, exactly.
    assert usage["cost_pusd"] == 67_500_000 + 187_500
    assert usage["input_tokens"] == 1001 and usage["output_tokens"] == 201
    assert usage["cost_complete"] is True
    assert len(usage["calls"]) == 2

    ledger.record("stub", "other", 10, 5, table.get("other"))
    usage = ledger.to_dict()
    assert usage is not None
    assert usage["cost_complete"] is False
    assert usage["cost_pusd"] == 67_687_500  # unpriced calls never count as zero cost
    assert usage["calls"][-1]["cost_pusd"] is None
    assert usage["model"] == "other"


def test_unpriced_only_has_no_cost() -> None:
    ledger = UsageLedger()
    ledger.record("stub", "m", 3, 4, None)
    usage = ledger.to_dict()
    assert usage is not None and usage["cost_pusd"] is None and usage["cost_complete"] is False


def test_negative_tokens_count_as_zero() -> None:
    ledger = UsageLedger()
    ledger.record("stub", "m", -5, -1, Price(1, 1))
    usage = ledger.to_dict()
    assert usage is not None and usage["input_tokens"] == 0 and usage["cost_pusd"] == 0


def test_price_table_errors() -> None:
    for bad in ([], {"m": "3"}, {"m": {"input": "1"}}, {"m": {"input": "1", "output": "x"}}):
        with pytest.raises(AgentConfigError):
            PriceTable.from_mapping(bad)


def test_price_file() -> None:
    with tempfile.TemporaryDirectory() as d:
        p = Path(d) / "prices.json"
        p.write_text(json.dumps({"m": {"input": "2", "output": "4"}}))
        assert PriceTable.from_file(p).get("m") == Price(2_000_000, 4_000_000)
        p.write_text("{not json")
        with pytest.raises(AgentConfigError):
            PriceTable.from_file(p)


SCHEMA = {
    "type": "object",
    "properties": {
        "title": {"type": "string", "minLength": 3},
        "score": {"type": "integer", "minimum": 0, "maximum": 10},
        "tags": {"type": "array", "items": {"type": "string"}, "maxItems": 2},
        "kind": {"enum": ["a", "b"]},
    },
    "required": ["title", "score"],
    "additionalProperties": False,
}


@pytest.mark.parametrize(
    ("value", "errors"),
    [
        ({"title": "abc", "score": 3}, []),
        ({"title": "abc", "score": 3.0}, []),
        ({"title": "abc"}, ["/score: required"]),
        ({"title": "ab", "score": 3}, ["/title: minLength"]),
        ({"title": "abc", "score": 11}, ["/score: maximum"]),
        ({"title": "abc", "score": True}, ["/score: type"]),
        ({"title": "abc", "score": 1, "tags": ["x", 2]}, ["/tags/1: type"]),
        ({"title": "abc", "score": 1, "tags": ["x", "y", "z"]}, ["/tags: maxItems"]),
        ({"title": "abc", "score": 1, "kind": "c"}, ["/kind: enum"]),
        ({"title": "abc", "score": 1, "extra": 1}, ["/: additionalProperties"]),
        ("text", ["/: type"]),
    ],
)
def test_validate(value: object, errors: list[str]) -> None:
    assert validate(value, SCHEMA) == errors


def test_validate_never_echoes_values() -> None:
    problems = validate({"title": "SYNTH-PROMPT-7f3a", "score": "SYNTH-SECRET-91c2"}, SCHEMA)
    assert problems == ["/score: type"]
    assert "SYNTH" not in " ".join(problems)


def test_validate_combinators() -> None:
    s = {"anyOf": [{"type": "string"}, {"type": "integer"}]}
    assert validate("x", s) == [] and validate(1, s) == [] and validate(1.5, s) == ["/: anyOf"]
    one = {"oneOf": [{"type": "number"}, {"type": "integer"}]}
    assert validate(1.5, one) == [] and validate(1, one) == ["/: oneOf"]
    strings = {"type": "object", "additionalProperties": {"type": "string"}}
    assert validate({"a": 1}, strings) == ["/*: type"]  # data keys are redacted
    assert validate("abc", {"type": "string", "pattern": "^a"}) == []
    assert validate("x/y", {"properties": {"a/b": {"type": "string"}}}) == []


@pytest.mark.parametrize(
    ("schema", "good", "bad", "error"),
    [
        ({"not": {"type": "string"}}, 1, "x", "/: not"),
        ({"multipleOf": 0.1}, 0.3, 0.35, "/: multipleOf"),
        ({"multipleOf": 5}, 10, 12, "/: multipleOf"),
        ({"type": "array", "uniqueItems": True}, [1, "1", True], [1, 1.0], "/: uniqueItems"),
        ({"type": "object", "minProperties": 1}, {"a": 1}, {}, "/: minProperties"),
        ({"type": "object", "maxProperties": 1}, {"a": 1}, {"a": 1, "b": 2}, "/: maxProperties"),
        ({"properties": {"n": {"not": {"const": 0}}}}, {"n": 1}, {"n": 0}, "/n: not"),
    ],
)
def test_more_keywords_are_enforced(
    schema: dict[str, object], good: object, bad: object, error: str
) -> None:
    assert validate(good, schema) == []
    assert validate(bad, schema) == [error]


@pytest.mark.parametrize(
    "schema",
    [
        {"$ref": "#/$defs/x", "$defs": {"x": {"type": "string"}}},
        {"properties": {"a": {"$ref": "#/x"}}},
        {"type": "object", "patternProperties": {"^a": {"type": "string"}}},
        {"if": {"type": "string"}, "then": {"minLength": 2}},
        {"type": "array", "prefixItems": [{"type": "string"}]},
        {"anyOf": [{"type": "string"}, {"contains": {"type": "integer"}}]},
        {"items": {"dependentRequired": {"a": ["b"]}}},
    ],
)
def test_unsupported_keywords_are_refused_not_ignored(schema: dict[str, object]) -> None:
    assert unsupported(schema)
    with pytest.raises(AgentConfigError, match="unsupported keywords"):
        validate("anything", schema)


@pytest.mark.parametrize(
    ("schema", "value", "ok"),
    [
        ({"const": {"enabled": True}}, {"enabled": True}, True),
        ({"const": {"enabled": True}}, {"enabled": 1}, False),
        ({"const": {"n": 1}}, {"n": 1.0}, True),
        ({"const": {"n": 1}}, {"n": True}, False),
        ({"enum": [[True]]}, [True], True),
        ({"enum": [[True]]}, [1], False),
        ({"enum": [[1, {"a": False}]]}, [1.0, {"a": False}], True),
        ({"enum": [[1, {"a": False}]]}, [1, {"a": 0}], False),
        ({"const": {"a": 1}}, {"a": 1, "b": 2}, False),
        ({"const": [1, 2]}, [1, 2, 3], False),
        ({"const": "1"}, 1, False),
        ({"const": None}, False, False),
    ],
)
def test_enum_and_const_use_json_equality_at_every_depth(
    schema: dict[str, object], value: object, ok: bool
) -> None:
    assert (validate(value, schema) == []) is ok


BIG = 2**53  # the first integer a float cannot follow exactly


@pytest.mark.parametrize(
    ("items", "unique"),
    [
        ([BIG, BIG + 1], True),
        ([BIG + 1, BIG + 1], False),
        ([10**400, 10**400 + 1], True),
        ([10**400, 10**400], False),
        ([{"n": BIG}, {"n": BIG + 1}], True),
        ([[BIG, {"a": [BIG + 1]}], [BIG, {"a": [BIG + 1]}]], False),
        ([[BIG, {"a": [BIG + 1]}], [BIG, {"a": [BIG]}]], True),
        ([1, 1.0], False),
        ([1, True], True),
        ([{"a": 1, "b": 2}, {"b": 2, "a": 1}], False),
    ],
)
def test_unique_items_compare_exactly(items: list[object], unique: bool) -> None:
    schema = {"type": "array", "uniqueItems": True}
    assert (validate(items, schema) == []) is unique


SECRET_KEY = "SYNTH-SECRET-KEY-5b1e"


def test_errors_never_name_keys_taken_from_the_data() -> None:
    schema = {
        "type": "object",
        "properties": {"known": {"type": "object", "additionalProperties": {"type": "string"}}},
        "additionalProperties": {"type": "integer"},
    }
    data = {SECRET_KEY: "not an integer", "known": {SECRET_KEY: 5}}
    problems = validate(data, schema)
    assert sorted(problems) == ["/*: type", "/known/*: type"]
    assert SECRET_KEY not in " ".join(problems)
    # Keys declared by the schema are still named.
    assert validate({"known": 1}, schema) == ["/known: type"]


def test_annotations_are_accepted() -> None:
    schema = {"$schema": "x", "title": "t", "description": "d", "format": "email", "default": "a"}
    assert unsupported(schema) == [] and validate("a", schema) == []
    assert unsupported({"properties": {"a": {"type": "integer"}}, "required": ["a"]}) == []
