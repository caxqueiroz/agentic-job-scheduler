"""A linear job: fetch a document, summarise it, publish the summary."""

from datetime import timedelta

import ajs


@ajs.task(
    retries=3,
    start_to_close=timedelta(minutes=5),
    heartbeat=30,
    outputs={"text": {"type": "string"}},
)
def fetch(url: str) -> dict[str, str]:
    return {"text": f"contents of {url}"}


@ajs.llm_task(
    model="stub-model",
    retries=ajs.RetryPolicy(
        maximum_attempts=5,
        initial_interval=1.5,
        backoff_coefficient=2.0,
        maximum_interval=timedelta(minutes=1),
        non_retryable_errors=["ModelRefusal"],
    ),
    start_to_close=120,
    outputs={"summary": {"type": "string"}},
)
def summarize(text: str, style: str = "short") -> dict[str, str]:
    return {"summary": text[:40] if style == "short" else text}


@ajs.tool_task(
    tool="blog.publish",
    idempotency="keyed",
    idempotency_key="{run_id}-{task_id}",
    start_to_close=60,
)
def publish(summary: str, channel: str) -> None:
    return None


@ajs.job(
    name="linear",
    description="Fetch a page, summarise it and publish the summary.",
    input_schema={
        "type": "object",
        "properties": {"url": {"type": "string"}},
        "required": ["url"],
    },
    schedule=ajs.Schedule(cron="0 6 * * MON-FRI", timezone="Europe/Lisbon"),
)
def linear() -> None:
    page = fetch(url=ajs.job_input("url"))
    short = summarize(text=page.output("text"), style="short")
    short >> publish(summary=short.output("summary"), channel="example-channel")
