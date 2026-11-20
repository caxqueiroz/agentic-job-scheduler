"""A job with a flaky tool: retries, a classified failure, retry from a task.

``prepare_order`` does the upstream work and records the run it ran in.
``lookup`` is a ``tool`` task: it returns the arguments, and the worker calls
the HTTP tool ``inventory.lookup`` that ``AJS_TOOLS_FILE`` declares
(``examples/tools.json``, served by ``examples/flaky_tool_server.py``). Each
call carries the task's idempotency key.

- ``mode: "flaky"`` with ``fail_first: 2``: the tool answers 503 twice, so
  ``lookup`` fails twice with a ``ToolError`` and succeeds on its third and
  last attempt.
- ``mode: "broken"``: the tool answers 503 until it is healed, so the run
  fails after three attempts. ``ajs explain``, the MCP tool
  ``explain_failure`` and ``RunService.ExplainFailure`` classify it as
  ``tool_error``. Once the tool is healed, ``RunService.RetryRun`` with
  ``from_task_id: "lookup"`` reuses ``prepare_order``'s outputs and runs
  ``lookup`` again.

Synthetic data only.
"""

from datetime import timedelta

import ajs


@ajs.task(
    outputs={
        "sku": {"type": "string"},
        "quantity": {"type": "integer"},
        "prepared_in": {"type": "string"},
    }
)
def prepare_order(sku: str, quantity: int) -> dict[str, object]:
    ctx = ajs.current_task()
    ctx.logger.info("prepared order for %s", sku)
    return {"sku": sku, "quantity": quantity, "prepared_in": ctx.run_id}


@ajs.tool_task(
    tool="inventory.lookup",
    idempotency="keyed",
    idempotency_key="{run_id}-{task_id}",
    retries=ajs.RetryPolicy(
        maximum_attempts=3,
        initial_interval=timedelta(seconds=1),
        backoff_coefficient=1.0,
    ),
    outputs={
        "sku": {"type": "string"},
        "available": {"type": "integer"},
        "calls": {"type": "integer"},
    },
)
def lookup(sku: str, quantity: int, fail_first: int, mode: str) -> dict[str, object]:
    return {"sku": sku, "quantity": quantity, "fail_first": fail_first, "mode": mode}


@ajs.job(
    name="flaky_tool",
    description="Prepare an order, then look up stock with a flaky inventory tool.",
    input_schema={
        "type": "object",
        "properties": {
            "sku": {"type": "string", "minLength": 1},
            "quantity": {"type": "integer", "minimum": 1},
            "fail_first": {"type": "integer", "minimum": 0},
            "mode": {"enum": ["flaky", "broken"]},
        },
        "required": ["sku", "quantity", "fail_first", "mode"],
    },
)
def flaky_tool() -> None:
    order = prepare_order(sku=ajs.job_input("sku"), quantity=ajs.job_input("quantity"))
    lookup(
        sku=order.output("sku"),
        quantity=order.output("quantity"),
        fail_first=ajs.job_input("fail_first"),
        mode=ajs.job_input("mode"),
    )
