"""A job that must finish early: the product catalogue refresh.

Every business day (calendar ``br``) at 05:00 in Sao Paulo, the catalogue is
rebuilt so the shop opens with fresh data. A run that is still going two
hours after its scheduled time is late: ``late_after=timedelta(hours=2)``.
The run goes on and is not cancelled; it is flagged once, at the due time,
and shown as late by ``ajs runs``, ``ajs status``, the MCP tool
``get_run`` and the UI, and ``ajs runs --late`` lists only such runs.
``late_after`` must be positive and shorter than ``run_timeout``.

The optional input ``delay_seconds`` (0 to 60, default 0) stands in for a
slow entity resolution: the first task sleeps that long. The end-to-end
suite uses it to make a run late on purpose.

Deploying needs the calendar to exist: ``ajs calendar create br``.

Synthetic data only.
"""

import time
from datetime import timedelta

import ajs

#: The synthetic entities a refresh resolves.
ENTITIES = ("sku-1001", "sku-1002", "sku-1003")


@ajs.task(outputs={"entities": {"type": "integer"}})
def resolve_entities(delay_seconds: int = 0) -> dict[str, int]:
    ajs.current_task().logger.info("resolving %d entities", len(ENTITIES))
    time.sleep(delay_seconds)
    return {"entities": len(ENTITIES)}


@ajs.task(outputs={"refreshed": {"type": "integer"}})
def refresh_catalogue() -> dict[str, int]:
    ajs.current_task().logger.info("refreshing the catalogue")
    return {"refreshed": len(ENTITIES)}


@ajs.job(
    name="catalogue",
    description="Resolve the entities and refresh the catalogue; late after two hours.",
    input_schema={
        "type": "object",
        "properties": {"delay_seconds": {"type": "integer", "minimum": 0, "maximum": 60}},
    },
    late_after=timedelta(hours=2),
    schedule=ajs.Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br"),
)
def catalogue() -> None:
    resolved = resolve_entities(delay_seconds=ajs.job_input("delay_seconds"))
    refresh = refresh_catalogue()
    resolved >> refresh
