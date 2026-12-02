"""A job that waits for an event: client reports after the month-end close.

On the first business day of each month (calendar ``br``) at 10:00 in
Sao Paulo, the run waits up to ten hours for the event ``month_end_close``.
The finance system sends it when the books are closed, with the period as
its body, through ``ajs event send``, the MCP tool ``send_event``,
``RunService.SendEvent`` or the job's event webhook. An event sent up to
five days earlier also counts, so a close that finished before the run
started does not make it wait. Without the event the step fails with
``EventNotReceived``.

Deploying needs the calendar to exist: ``ajs calendar create br``.

Synthetic data only.
"""

from datetime import timedelta

import ajs


@ajs.task(outputs={"report": {"type": "string"}})
def build_reports(period: dict[str, str]) -> dict[str, str]:
    # The event body is whatever the sender posted: nothing at all arrives as null.
    if not isinstance(period, dict) or "period" not in period:
        raise ValueError('event month_end_close body must be an object with "period"')
    ajs.current_task().logger.info("building the client reports")
    return {"report": f"Client reports for {period['period']}"}


month_end_close = ajs.wait_for_event(
    "month_end_close",
    timeout=timedelta(hours=10),
    accept_since=timedelta(days=5),
)


@ajs.job(
    name="client_reports",
    description="After the month-end close event, build the client reports.",
    input_schema={"type": "object"},
    schedule=ajs.Schedule.business_day(1, at="10:00", timezone="America/Sao_Paulo", calendar="br"),
)
def client_reports() -> None:
    close = month_end_close()
    close >> build_reports(period=close.output("body"))
