"""A job that waits for an event, for the Go decode tests."""

from datetime import timedelta

import ajs


@ajs.task
def report(payload: object) -> None:
    return None


close = ajs.wait_for_event(
    "month_end_close", timeout=timedelta(hours=10), accept_since=timedelta(days=5), task_id="close"
)


@ajs.job(name="event-wait")
def event_wait() -> None:
    wait = close()
    report(payload=wait.output("body"))
