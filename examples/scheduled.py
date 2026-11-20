"""A scheduled job: a digest that runs every minute.

Deploying it creates the job's Temporal Schedule, which starts a run every
minute (with empty inputs, so the input schema accepts ``{}``). Every
minute keeps the end-to-end suite short; for real use pick a cron such as
``"0 6 * * MON-FRI"``, and pause a schedule you no longer want with
``ScheduleService/PauseSchedule``. A run due while the last one is still
running is skipped.

Synthetic data only.
"""

import ajs

#: The synthetic items a digest collects.
ITEMS = ("build passed", "two reviews waiting", "one release planned")


@ajs.task(outputs={"items": {"type": "integer"}})
def collect() -> dict[str, int]:
    ajs.current_task().logger.info("collecting %d items", len(ITEMS))
    return {"items": len(ITEMS)}


@ajs.task(outputs={"digest": {"type": "string"}})
def compose(items: int) -> dict[str, str]:
    return {"digest": f"{items} items today"}


@ajs.job(
    name="digest",
    description="Collect the day's items and compose a digest, every minute.",
    input_schema={"type": "object"},
    schedule=ajs.Schedule("* * * * *", timezone="UTC", overlap="skip"),
)
def digest() -> None:
    found = collect()
    compose(items=found.output("items"))
