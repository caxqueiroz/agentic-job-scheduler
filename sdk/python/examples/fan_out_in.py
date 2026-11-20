"""Fan-out and fan-in: summarise each document of a list, then combine.

``summarize`` runs once per document listed by ``list_docs``; ``translate``
runs once per language of a literal list. ``combine`` receives both lists of
results, ordered like their inputs, and runs even when a list is empty.
"""

import ajs


@ajs.task(outputs={"docs": {"type": "array", "items": {"type": "string"}}})
def list_docs(folder: str) -> dict[str, list[str]]:
    return {"docs": [f"{folder}/a.txt", f"{folder}/b.txt"]}


@ajs.task(outputs={"summary": {"type": "string"}}, retries=2)
def summarize(doc: str, words: int) -> dict[str, str]:
    return {"summary": f"{doc} in {words} words"}


@ajs.task(outputs={"title": {"type": "string"}})
def translate(language: str, text: str) -> dict[str, str]:
    return {"title": f"[{language}] {text}"}


@ajs.task(outputs={"report": {"type": "string"}})
def combine(summaries: list[str], titles: list[str]) -> dict[str, str]:
    return {"report": "\n".join(summaries + titles)}


@ajs.job(
    name="fan-out-in",
    input_schema={"type": "object", "properties": {"folder": {"type": "string"}}},
)
def fan_out_in() -> None:
    docs = list_docs(folder=ajs.job_input("folder"))
    summaries = summarize.map(over=docs.output("docs"), item="doc", max_parallel=4, words=50)
    titles = translate.map(over=["en", "pt", "fr"], item="language", text="Weekly report")
    combine(summaries=summaries.output("summary"), titles=titles.output("title"))
