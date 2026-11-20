"""Token use and cost of a task attempt, with exact prices.

Prices are configured per deployment as decimal strings in USD per million
tokens, for example ``"3.00"`` or ``"0.0375"``. Costs are integers in
pico-USD (1e-12 USD): one USD per million tokens is 1,000,000 pico-USD per
token, so a price with at most six decimals is an exact integer per token and
no step rounds. A call whose model has no price records its tokens but no
cost, and marks the usage incomplete: a missing price never counts as zero.
"""

from __future__ import annotations

import json
import threading
from collections.abc import Mapping
from dataclasses import dataclass, field
from decimal import Decimal, InvalidOperation
from pathlib import Path
from typing import Any, Final

from .errors import AgentConfigError

#: pico-USD per token for a price of one USD per million tokens.
PUSD_PER_USD_PER_MTOK: Final = 1_000_000
#: Prices may have at most this many decimals.
MAX_PRICE_DECIMALS: Final = 6
#: The run index keeps at most this many calls per attempt.
MAX_CALLS: Final = 100


def parse_price(text: object) -> int:
    """Return a price in USD per million tokens as pico-USD per token.

    Raises :class:`~ajs.errors.AgentConfigError` for anything that is not a
    non-negative decimal string with at most six decimals.
    """
    if not isinstance(text, str):
        raise AgentConfigError("prices", "a price must be a decimal string, e.g. \"3.00\"")
    try:
        d = Decimal(text.strip())
    except InvalidOperation:
        raise AgentConfigError("prices", "a price is not a decimal number") from None
    if not d.is_finite() or d < 0:
        raise AgentConfigError("prices", "a price must be a finite, non-negative number")
    exponent = d.as_tuple().exponent
    if isinstance(exponent, int) and exponent < -MAX_PRICE_DECIMALS:
        raise AgentConfigError("prices", f"a price has more than {MAX_PRICE_DECIMALS} decimals")
    value = d * PUSD_PER_USD_PER_MTOK
    if value != value.to_integral_value():  # pragma: no cover - excluded by the exponent check
        raise AgentConfigError("prices", "a price is not exact in pico-USD")
    return int(value)


@dataclass(frozen=True)
class Price:
    """Pico-USD per input and per output token."""

    input_pusd: int
    output_pusd: int

    def cost(self, input_tokens: int, output_tokens: int) -> int:
        return input_tokens * self.input_pusd + output_tokens * self.output_pusd


@dataclass(frozen=True)
class PriceTable:
    """Prices per model name."""

    prices: Mapping[str, Price] = field(default_factory=dict)

    @classmethod
    def from_mapping(cls, data: object) -> PriceTable:
        """Read ``{"<model>": {"input": "3.00", "output": "15.00"}, ...}``."""
        if not isinstance(data, Mapping):
            raise AgentConfigError("prices", "the price table must be a JSON object of models")
        out: dict[str, Price] = {}
        for model, entry in data.items():
            if not isinstance(model, str) or not isinstance(entry, Mapping):
                raise AgentConfigError(
                    "prices", "each model needs an object with input and output prices"
                )
            if "input" not in entry or "output" not in entry:
                raise AgentConfigError("prices", "each model needs input and output prices")
            out[model] = Price(parse_price(entry["input"]), parse_price(entry["output"]))
        return cls(out)

    @classmethod
    def from_file(cls, path: str | Path) -> PriceTable:
        try:
            data = json.loads(Path(path).read_text(encoding="utf-8"))
        except (OSError, ValueError):
            raise AgentConfigError("prices", "the price file cannot be read as JSON") from None
        return cls.from_mapping(data)

    def get(self, model: str) -> Price | None:
        return self.prices.get(model)


@dataclass(frozen=True)
class Call:
    """One language model call."""

    provider: str
    model: str
    input_tokens: int
    output_tokens: int
    #: None when the model has no configured price.
    cost_pusd: int | None

    def to_dict(self) -> dict[str, Any]:
        return {
            "provider": self.provider,
            "model": self.model,
            "input_tokens": self.input_tokens,
            "output_tokens": self.output_tokens,
            "cost_pusd": self.cost_pusd,
        }


class UsageLedger:
    """The calls of one task attempt. Safe to use from several threads."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._calls: list[Call] = []

    def record(
        self, provider: str, model: str, input_tokens: int, output_tokens: int, price: Price | None
    ) -> Call:
        """Record a call. Negative token counts from a provider count as 0."""
        i, o = max(int(input_tokens), 0), max(int(output_tokens), 0)
        call = Call(provider, model, i, o, price.cost(i, o) if price is not None else None)
        with self._lock:
            self._calls.append(call)
        return call

    @property
    def calls(self) -> list[Call]:
        with self._lock:
            return list(self._calls)

    def __bool__(self) -> bool:
        with self._lock:
            return bool(self._calls)

    def to_dict(self) -> dict[str, Any] | None:
        """Return the usage as the orchestrator reads it, or None without calls."""
        calls = self.calls
        if not calls:
            return None
        priced = [c.cost_pusd for c in calls if c.cost_pusd is not None]
        return {
            "input_tokens": sum(c.input_tokens for c in calls),
            "output_tokens": sum(c.output_tokens for c in calls),
            "cost_pusd": sum(priced) if priced else None,
            "cost_complete": len(priced) == len(calls),
            "model": calls[-1].model,
            "provider": calls[-1].provider,
            "calls": [c.to_dict() for c in calls[:MAX_CALLS]],
        }
