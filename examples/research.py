"""A research agent: read each source with a language model, then summarise.

``note`` fans out over the run's ``sources``, one ``llm`` task per source (at
most two at a time). ``summary`` asks the model for a summary of every
note's claim, and ``report`` puts the answer together. Each model call's
tokens and cost are recorded per attempt; ``GetRun`` shows them per task and
in total.

Synthetic data only. With the stub provider (the default) no call leaves
the worker, and answers are built from the output schemas.
"""

import ajs

MODEL = "stub-model"


@ajs.llm_task(
    model=MODEL,
    outputs={
        "claim": {"type": "string"},
        "confidence": {"type": "number", "minimum": 0},
    },
)
def note(topic: str, source: str) -> ajs.Prompt:
    ctx = ajs.current_task()
    ctx.logger.info("reading source %s", ctx.item_index)
    return ajs.Prompt(
        system="You are a careful research assistant. Answer in JSON.",
        user=f"Topic: {topic}. Source: {source}. State the source's main claim about the topic.",
    )


@ajs.llm_task(model=MODEL, outputs={"summary": {"type": "string"}})
def summary(topic: str, claims: list[str]) -> ajs.Prompt:
    ctx = ajs.current_task()
    ctx.logger.info("summarising %d claims", len(claims))
    listed = "; ".join(claims)
    return ajs.Prompt(user=f"Summarise what the sources say about {topic}: {listed}")


@ajs.task(
    outputs={
        "topic": {"type": "string"},
        "sources_read": {"type": "integer"},
        "summary": {"type": "string"},
    }
)
def report(topic: str, claims: list[str], text: str) -> dict[str, object]:
    return {"topic": topic, "sources_read": len(claims), "summary": text}


@ajs.job(
    name="research",
    description="Read each source with a language model, then summarise what they say.",
    input_schema={
        "type": "object",
        "properties": {
            "topic": {"type": "string", "minLength": 1},
            "sources": {"type": "array", "items": {"type": "string"}, "minItems": 1},
        },
        "required": ["topic", "sources"],
    },
)
def research() -> None:
    notes = note.map(
        over=ajs.job_input("sources"),
        item="source",
        max_parallel=2,
        topic=ajs.job_input("topic"),
    )
    answer = summary(topic=ajs.job_input("topic"), claims=notes.output("claim"))
    report(
        topic=ajs.job_input("topic"),
        claims=notes.output("claim"),
        text=answer.output("summary"),
    )
