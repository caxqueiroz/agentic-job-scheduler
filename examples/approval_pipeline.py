"""A pipeline with a human approval step.

``prepare`` drafts release notes, then the run waits at ``review`` until a
person (or an agent with scope ``approve``) approves or rejects it, through
the UI, ``ajs approve``/``ajs reject``, the MCP tools ``approve``/``reject``
or ``RunService.Approve``/``Reject``. Approved: ``publish`` runs. Rejected:
``notify`` tells the author why, and ``publish`` is skipped. Without a
decision within an hour the step is rejected.

Synthetic data only.
"""

from datetime import timedelta

import ajs


@ajs.task(outputs={"draft": {"type": "string"}})
def prepare(title: str) -> dict[str, str]:
    ajs.current_task().logger.info("drafting release notes")
    return {"draft": f"Release notes: {title}"}


review = ajs.approval("review", message="Publish these release notes?", wait=timedelta(hours=1))


@ajs.task(
    idempotency="keyed",
    idempotency_key="{run_id}-{task_id}",
    outputs={"published": {"type": "string"}},
)
def publish(draft: str) -> dict[str, str]:
    ajs.current_task().logger.info("publishing the draft")
    return {"published": draft}


@ajs.task(outputs={"notified": {"type": "string"}})
def notify(comment: str) -> dict[str, str]:
    ajs.current_task().logger.info("telling the author")
    return {"notified": comment}


@ajs.job(
    name="approval_pipeline",
    description="Draft release notes, wait for a person to approve them, then publish.",
    input_schema={
        "type": "object",
        "properties": {"title": {"type": "string", "minLength": 1}},
        "required": ["title"],
    },
)
def approval_pipeline() -> None:
    draft = prepare(title=ajs.job_input("title"))
    decision = review(draft=draft.output("draft"))
    decision.when("approved", is_true=True) >> publish(draft=draft.output("draft"))
    decision.when("approved", is_false=True) >> notify(comment=decision.output("comment"))
