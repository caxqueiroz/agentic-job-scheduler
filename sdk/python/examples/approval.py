"""An approval step: a person approves a draft before it is published."""

from datetime import timedelta

import ajs


@ajs.llm_task(model="stub-model", outputs={"draft": {"type": "string"}})
def write_draft(topic: str) -> dict[str, str]:
    return {"draft": f"A short post about {topic}."}


review = ajs.approval("review", message="Publish this draft?", wait=timedelta(days=2))


@ajs.tool_task(
    tool="blog.publish",
    idempotency="keyed",
    idempotency_key="{run_id}-{task_id}",
)
def publish(draft: str) -> None:
    return None


@ajs.task(idempotency="not_idempotent", retries=0)
def notify_author(comment: str) -> None:
    return None


@ajs.job(
    name="approval",
    description="Draft a post, wait for approval, then publish or tell the author why not.",
    input_schema={"type": "object", "properties": {"topic": {"type": "string"}}},
)
def approval_job() -> None:
    draft = write_draft(topic=ajs.job_input("topic"))
    decision = review(draft=draft.output("draft"))
    decision.when("approved", is_true=True) >> publish(draft=draft.output("draft"))
    decision.when("approved", is_false=True) >> notify_author(comment=decision.output("comment"))
