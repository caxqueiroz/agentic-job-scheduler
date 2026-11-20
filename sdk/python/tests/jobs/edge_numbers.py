"""A job whose spec holds awkward numbers and strings, for the cross-language hash test."""

import ajs

AWKWARD = {
    "one_point_zero": 1.0,
    "tenth": 0.1,
    "big": 1e21,
    "just_below_big": 1e20,
    "tiny": 1e-7,
    "small": 1e-6,
    "negative_zero": -0.0,
    "max_safe": 2**53,
    "thirds": 333333333.33333329,
    "subnormal": 5e-324,
    "caf\u00e9 \u20ac": "\u00f6\u2028\u2029\u007f",
    "\U0001f600 emoji": "\U0001f600",
    "\ufb33 dalet": "control \u0001\u001f\b\f\n\r\t \"quoted\" \\",
}


@ajs.task(
    outputs={"score": {"type": "number", "minimum": -0.5, "maximum": 1e21}},
    config={"awkward": AWKWARD, "list": [1.0, 2.5, -1e-7, 1e300]},
    retries=ajs.RetryPolicy(maximum_attempts=3, backoff_coefficient=1.5, initial_interval=0.25),
    start_to_close=0.001,
)
def score(values: dict[str, object], factor: float) -> dict[str, float]:
    return {"score": factor}


@ajs.task
def report(note: str) -> None:
    return None


@ajs.job(
    name="edge-numbers",
    description="Numbers and strings that JSON encoders disagree on: \u00e9 \U0001f600 \u2028",
    input_schema={
        "type": "object",
        "properties": {"factor": {"type": "number", "minimum": 0.5, "maximum": 1e21}},
    },
)
def edge_numbers() -> None:
    result = score(values=AWKWARD, factor=ajs.job_input("factor"))
    result.when("score", equals=1e21) >> report(note="\u00e9\u2028")
    result.when("score", in_=[0.1, -0.0, 2**53]) >> report.with_id("report_small")(note="small")
