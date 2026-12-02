"""A job on the first business day of each month, for the Go decode tests."""

import ajs


@ajs.task
def report() -> None:
    return None


@ajs.job(
    name="business-day",
    schedule=ajs.Schedule.business_day(1, at="10:00", timezone="America/Sao_Paulo", calendar="br"),
)
def business_day() -> None:
    report()
