"""A job that is flagged late after 30 minutes, for the Go decode tests."""

from datetime import timedelta

import ajs


@ajs.task
def report() -> None:
    return None


@ajs.job(name="late-run", late_after=timedelta(minutes=30))
def late_run() -> None:
    report()
