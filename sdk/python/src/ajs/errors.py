"""Errors raised while defining and building jobs."""

from __future__ import annotations

from collections.abc import Sequence


class SpecError(ValueError):
    """A job definition is invalid.

    ``problems`` lists every problem found, one line each, so a single build
    reports all of them at once.
    """

    def __init__(self, problems: Sequence[str], *, job: str | None = None) -> None:
        self.problems = list(problems)
        self.job = job
        if job is None:
            message = "; ".join(self.problems)
        else:
            lines = "\n".join(f"  - {p}" for p in self.problems)
            count = len(self.problems)
            noun = "problem" if count == 1 else "problems"
            message = f"job {job!r} is invalid ({count} {noun}):\n{lines}"
        super().__init__(message)
