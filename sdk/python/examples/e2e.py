"""Jobs for the end-to-end test (``deploy/e2e.sh``). Synthetic data only.

``e2e_ok`` splits a text into words, measures each word in a fan-out and adds
the lengths up. ``split`` runs longer than its heartbeat timeout, so it only
succeeds because the worker heartbeats. ``e2e_fail`` has a task that fails on
every attempt: the run fails after two attempts, with the error in the run
index.
"""

import time
from datetime import timedelta

import ajs


@ajs.task(
    start_to_close=timedelta(seconds=60),
    heartbeat=timedelta(seconds=1),
    outputs={"words": {"type": "array"}},
)
def split(text: str, pause: float = 3.0) -> dict[str, object]:
    ctx = ajs.current_task()
    ctx.logger.info("splitting %d characters", len(text))
    time.sleep(pause)  # three heartbeat timeouts: the worker's heartbeats keep it alive
    return {"words": text.split()}


@ajs.task(outputs={"length": {"type": "integer"}})
def measure(word: str) -> dict[str, object]:
    ctx = ajs.current_task()
    ctx.logger.info("measuring item %s", ctx.item_index)
    return {"length": len(word)}


@ajs.task(
    idempotency="keyed",
    idempotency_key="{run_id}:{task_id}:report",
    outputs={"total": {"type": "integer"}, "key": {"type": "string"}},
)
def total(lengths: list[int]) -> dict[str, object]:
    ctx = ajs.current_task()
    ctx.logger.info("adding %d lengths", len(lengths))
    return {"total": sum(lengths), "key": ctx.idempotency_key}


@ajs.job(
    name="e2e_ok",
    description="Split a text, measure each word, add the lengths up.",
    input_schema={
        "type": "object",
        "properties": {"text": {"type": "string"}},
        "required": ["text"],
    },
)
def e2e_ok() -> None:
    words = split(text=ajs.job_input("text"))
    sizes = measure.map(over=words.output("words"), item="word", max_parallel=2)
    total(lengths=sizes.output("length"))


class SyntheticServiceError(Exception):
    """Raised by the task that always fails."""


@ajs.task(retries=ajs.RetryPolicy(maximum_attempts=2, initial_interval=timedelta(seconds=1)))
def always_fails(order: str) -> None:
    ctx = ajs.current_task()
    ctx.logger.warning("attempt %d of order %s", ctx.attempt, order)
    raise SyntheticServiceError(f"synthetic service unavailable for order {order}")


@ajs.job(
    name="e2e_fail",
    description="A task that fails on every attempt.",
    input_schema={
        "type": "object",
        "properties": {"order": {"type": "string"}},
        "required": ["order"],
    },
)
def e2e_fail() -> None:
    always_fails(order=ajs.job_input("order"))
