"""Conditional edges: route a ticket on its classified category."""

import ajs


@ajs.llm_task(
    model="stub-model",
    outputs={
        "category": {"type": "string", "enum": ["bug", "question", "other"]},
        "urgent": {"type": "boolean"},
    },
)
def classify(ticket: str) -> dict[str, object]:
    return {"category": "bug", "urgent": False}


@ajs.task
def open_issue(ticket: str) -> None:
    return None


@ajs.task
def answer(ticket: str) -> None:
    return None


@ajs.task(idempotency="not_idempotent")
def page_on_call(ticket: str) -> None:
    return None


@ajs.job(
    name="conditional",
    input_schema={"type": "object", "properties": {"ticket": {"type": "string"}}},
)
def conditional() -> None:
    ticket = ajs.job_input("ticket")
    label = classify(ticket=ticket)
    label.when("category", equals="bug") >> open_issue(ticket=ticket)
    label.when("category", in_=["question", "other"]) >> answer(ticket=ticket)
    label.when("urgent", is_true=True) >> page_on_call(ticket=ticket)
