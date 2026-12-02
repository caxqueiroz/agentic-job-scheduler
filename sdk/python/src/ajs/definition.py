"""The job definition API: ``@job``, ``@task`` and the wiring between tasks.

A job body is ordinary Python that runs only while ``ajs.build`` builds the
spec. Inside it, calling a task does not run the task: it adds a node to the
graph and returns a :class:`TaskNode`. The body must therefore only declare
tasks and their wiring. It must not do I/O, read the clock or use randomness,
so the same code always gives the same spec and the same version.

Outside a job body, calling a task runs its function, which keeps task
functions easy to unit test.
"""

from __future__ import annotations

import contextvars
import copy
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from datetime import timedelta
from typing import Any, Final, Literal, overload

from ajs import clienttls, serviceauth
from ajs.clienttls import ClientTLS
from ajs.errors import SpecError
from ajs.serviceauth import CallerAssertion

type Kind = Literal["python", "llm", "tool", "approval", "event"]
type IdempotencyMode = Literal["idempotent", "not_idempotent", "keyed"]
type OverlapPolicy = Literal["skip", "buffer_one", "allow_all"]
type DurationLike = timedelta | int | float
type TaskFunction = Callable[..., Any]

KINDS: Final = ("python", "llm", "tool", "approval", "event")

#: Outputs every approval task has.
APPROVAL_OUTPUTS: Final[Mapping[str, Mapping[str, str]]] = {
    "approved": {"type": "boolean"},
    "comment": {"type": "string"},
}

#: Outputs every event task has.
EVENT_OUTPUTS: Final[Mapping[str, Mapping[str, str]]] = {
    "event_id": {"type": "string"},
    "received_at": {"type": "string"},
    "body": {},
}


class _Missing:
    def __repr__(self) -> str:
        return "<missing>"


MISSING: Final = _Missing()


@dataclass(frozen=True)
class RetryPolicy:
    """How a failed task is retried (Temporal's activity retry policy).

    ``maximum_attempts`` counts the first attempt; 0 means no limit.
    """

    maximum_attempts: int = 0
    initial_interval: DurationLike | None = None
    backoff_coefficient: float | None = None
    maximum_interval: DurationLike | None = None
    non_retryable_errors: Sequence[str] = ()


@dataclass(frozen=True)
class BusinessDay:
    """The ``n``-th business day of the month at ``at`` (``HH:MM``).

    ``n`` is 1..23 from the start of the month or -1..-23 from its end
    (-1 is the last business day). Months without that many business days
    are skipped.
    """

    n: int
    at: str


@dataclass(frozen=True)
class Schedule:
    """A cron schedule, evaluated in ``timezone``.

    ``overlap`` says what happens when a run is due while the previous
    scheduled run is still running: ``"skip"`` it (the default), start it
    when the running one ends (``"buffer_one"``, at most one waiting), or
    start it at once (``"allow_all"``).

    ``calendar`` names a business calendar of the job's namespace: the job
    then runs only at cron times whose local date is a business day. Use
    :meth:`business_day` to run on the Nth business day of each month
    instead.
    """

    cron: str = ""
    timezone: str = "UTC"
    overlap: OverlapPolicy = "skip"
    calendar: str | None = None
    rule: BusinessDay | None = None

    @classmethod
    def business_day(
        cls,
        n: int,
        *,
        at: str,
        calendar: str,
        timezone: str = "UTC",
        overlap: OverlapPolicy = "skip",
    ) -> Schedule:
        """Run at ``at`` on the ``n``-th business day of each month of ``calendar``."""
        return cls(timezone=timezone, overlap=overlap, calendar=calendar, rule=BusinessDay(n, at))


@dataclass(frozen=True)
class JobInput:
    """A reference to a top-level field of the run input."""

    field: str


def job_input(name: str) -> JobInput:
    """Bind a task argument to the run input field ``name``."""
    return JobInput(name)


@dataclass(frozen=True, eq=False)
class OutputRef:
    """A reference to one output of a task node."""

    node: TaskNode
    output: str


@dataclass(eq=False)
class FanOutDef:
    over: object
    item: str
    max_parallel: object


@dataclass(eq=False)
class EdgeDef:
    source: object
    target: object
    condition: ConditionDef | None
    explicit: bool


@dataclass(eq=False)
class ConditionDef:
    output: object
    operators: dict[str, object]


@dataclass(eq=False)
class Definition:
    """Everything a job body declared. Filled while the body runs."""

    job: Job
    nodes: list[TaskNode] = field(default_factory=list)
    edges: list[EdgeDef] = field(default_factory=list)


_CURRENT: contextvars.ContextVar[Definition | None] = contextvars.ContextVar(
    "ajs_definition", default=None
)


def current_definition() -> Definition | None:
    """Return the definition being built, or None outside a job body."""
    return _CURRENT.get()


def run_body(job: Job) -> Definition:
    """Run ``job``'s body in a fresh definition context and return what it declared."""
    if _CURRENT.get() is not None:
        raise SpecError(["ajs.build cannot be called inside a job body"])
    definition = Definition(job)
    token = _CURRENT.set(definition)
    try:
        job.fn()
    finally:
        _CURRENT.reset(token)
    return definition


class Task:
    """A task: a function plus its settings. Create it with ``@task``."""

    def __init__(
        self,
        fn: TaskFunction | None,
        *,
        task_id: str,
        kind: object = "python",
        retries: object = None,
        start_to_close: object = None,
        heartbeat: object = None,
        approval_wait: object = None,
        event_wait: object = None,
        accept_since: object = None,
        idempotency: object = None,
        idempotency_key: object = None,
        outputs: object = None,
        config: object = None,
        optional: object = False,
    ) -> None:
        self.fn = fn
        self.id = task_id
        self.kind = kind
        self.retries = retries
        self.start_to_close = start_to_close
        self.heartbeat = heartbeat
        self.approval_wait = approval_wait
        self.event_wait = event_wait
        self.accept_since = accept_since
        self.idempotency = idempotency
        self.idempotency_key = idempotency_key
        self.outputs = outputs
        self.config = config
        self.optional = optional

    def __repr__(self) -> str:
        return f"Task({self.id!r}, kind={self.kind!r})"

    def __call__(self, *args: Any, **kwargs: Any) -> Any:
        definition = _CURRENT.get()
        if definition is None:
            if self.fn is None:
                raise SpecError([f"task {self.id!r} can only be used inside a job body"])
            return self.fn(*args, **kwargs)
        if args:
            raise SpecError(
                [f"task {self.id!r}: inside a job body, pass inputs as keyword arguments"]
            )
        return self._add(definition, kwargs, None)

    def map(self, *, over: object, item: str, max_parallel: int = 0, **inputs: object) -> TaskNode:
        """Run this task once per element of ``over``.

        ``over`` is a list literal, ``job_input(...)`` or ``node.output(...)``.
        Each element is passed as the argument named ``item``.
        """
        definition = _CURRENT.get()
        if definition is None:
            raise SpecError([f"task {self.id!r}: map() can only be used inside a job body"])
        return self._add(definition, inputs, FanOutDef(over, item, max_parallel))

    def with_id(self, task_id: str) -> Task:
        """Return a copy of this task with another id, to use it twice in a job."""
        clone = copy.copy(self)
        clone.id = task_id
        return clone

    def _add(
        self, definition: Definition, inputs: dict[str, object], fan_out: FanOutDef | None
    ) -> TaskNode:
        node = TaskNode(definition, self, dict(inputs), fan_out)
        definition.nodes.append(node)
        return node


def _depend(source: object, target: object, condition: ConditionDef | None) -> None:
    definition = _CURRENT.get()
    if definition is None:
        raise SpecError(["dependencies (>> and <<) can only be declared inside a job body"])
    definition.edges.append(EdgeDef(source, target, condition, explicit=True))


def _nodes(value: object) -> list[object]:
    if isinstance(value, list | tuple):
        return list(value)
    return [value]


class TaskNode:
    """One use of a task in a job graph. Returned by calling a task in a job body."""

    def __init__(
        self,
        definition: Definition,
        task: Task,
        inputs: dict[str, object],
        fan_out: FanOutDef | None,
    ) -> None:
        self.definition = definition
        self.task = task
        self.inputs = inputs
        self.fan_out = fan_out

    @property
    def id(self) -> str:
        return self.task.id

    def __repr__(self) -> str:
        return f"TaskNode({self.id!r})"

    def output(self, name: str) -> OutputRef:
        """Refer to the output ``name`` of this node, to bind it to another task."""
        return OutputRef(self, name)

    def when(
        self,
        output: str,
        *,
        equals: object = MISSING,
        not_equals: object = MISSING,
        in_: object = MISSING,
        is_true: object = MISSING,
        is_false: object = MISSING,
    ) -> Branch:
        """Start a conditional edge: ``a.when("decision", equals="go") >> b``."""
        operators = {
            name: value
            for name, value in (
                ("equals", equals),
                ("not_equals", not_equals),
                ("in_", in_),
                ("is_true", is_true),
                ("is_false", is_false),
            )
            if value is not MISSING
        }
        return Branch(self, ConditionDef(output, operators))

    def __rshift__(self, other: object) -> Any:
        for target in _nodes(other):
            _depend(self, target, None)
        return other

    def __rrshift__(self, other: object) -> Any:
        for source in _nodes(other):
            _depend(source, self, None)
        return self

    def __lshift__(self, other: object) -> Any:
        if isinstance(other, Branch):
            other >> self
            return other
        for source in _nodes(other):
            _depend(source, self, None)
        return other

    def __rlshift__(self, other: object) -> Any:
        for target in _nodes(other):
            _depend(self, target, None)
        return self


class Branch:
    """A task node plus a condition on one of its outputs."""

    def __init__(self, node: TaskNode, condition: ConditionDef) -> None:
        self.node = node
        self.condition = condition

    def __rshift__(self, other: object) -> Any:
        for target in _nodes(other):
            _depend(self.node, target, self.condition)
        return other


class Job:
    """A job. Create it with ``@job`` and turn it into a spec with ``ajs.build``."""

    def __init__(
        self,
        fn: Callable[[], object],
        *,
        name: str,
        description: object = "",
        input_schema: object = None,
        schedule: object = None,
        run_timeout: object = None,
        late_after: object = None,
    ) -> None:
        self.fn = fn
        self.name = name
        self.description = description
        self.input_schema = input_schema
        self.schedule = schedule
        self.run_timeout = run_timeout
        self.late_after = late_after

    def __repr__(self) -> str:
        return f"Job({self.name!r})"

    def __call__(self) -> None:
        raise SpecError([f"job {self.name!r} is not called directly; use ajs.build(module)"])


def _task_decorator(
    fn: TaskFunction | None, kind: object, settings: dict[str, object]
) -> Task | Callable[[TaskFunction], Task]:
    def wrap(f: TaskFunction) -> Task:
        task_id = settings.pop("id", None)
        return Task(
            f,
            task_id=str(task_id) if task_id is not None else f.__name__,
            kind=kind,
            **settings,
        )

    if fn is not None:
        return wrap(fn)
    return wrap


def _check_tool_auth(config: Mapping[str, object] | None) -> None:
    """A tool task's tls and assertion settings are checked when the job is
    defined, whether they came from tool_task(tls=..., assertion=...) or as
    raw config: names, server name, claims and the serviceauth extra."""
    if not config:
        return
    if "tls" in config:
        clienttls.from_definition(config["tls"])
    if "assertion" in config:
        if "tls" not in config:
            raise SpecError(
                ["assertion needs tls: its sub claim is the client certificate's SPIFFE ID"]
            )
        serviceauth.from_definition(config["assertion"])


@overload
def task(fn: TaskFunction, /) -> Task: ...
@overload
def task(
    *,
    id: str | None = None,
    kind: Kind = "python",
    retries: int | RetryPolicy | None = None,
    start_to_close: DurationLike | None = None,
    heartbeat: DurationLike | None = None,
    idempotency: IdempotencyMode | None = None,
    idempotency_key: str | None = None,
    outputs: Mapping[str, Mapping[str, object]] | Sequence[str] | None = None,
    config: Mapping[str, object] | None = None,
    optional: bool = False,
) -> Callable[[TaskFunction], Task]: ...
def task(
    fn: TaskFunction | None = None,
    /,
    *,
    id: str | None = None,
    kind: Kind = "python",
    retries: int | RetryPolicy | None = None,
    start_to_close: DurationLike | None = None,
    heartbeat: DurationLike | None = None,
    idempotency: IdempotencyMode | None = None,
    idempotency_key: str | None = None,
    outputs: Mapping[str, Mapping[str, object]] | Sequence[str] | None = None,
    config: Mapping[str, object] | None = None,
    optional: bool = False,
) -> Task | Callable[[TaskFunction], Task]:
    """Declare a task. Use as ``@task`` or ``@task(retries=3, ...)``.

    ``retries`` is the number of retries after the first attempt, or a full
    :class:`RetryPolicy`. ``idempotency`` says whether running the task twice
    is safe: ``"idempotent"`` (the default except for tool tasks),
    ``"not_idempotent"`` (never retried) or ``"keyed"`` with an
    ``idempotency_key`` template such as ``"{run_id}-{task_id}"``.
    ``optional=True`` lets the run go on when the task fails; the tasks
    downstream of it are skipped.
    """
    if kind == "tool":
        _check_tool_auth(config)
    return _task_decorator(
        fn,
        kind,
        {
            "id": id,
            "retries": retries,
            "start_to_close": start_to_close,
            "heartbeat": heartbeat,
            "idempotency": idempotency,
            "idempotency_key": idempotency_key,
            "outputs": outputs,
            "config": config,
            "optional": optional,
        },
    )


def llm_task(
    *,
    id: str | None = None,
    model: str | None = None,
    retries: int | RetryPolicy | None = None,
    start_to_close: DurationLike | None = None,
    heartbeat: DurationLike | None = None,
    idempotency: IdempotencyMode | None = None,
    idempotency_key: str | None = None,
    outputs: Mapping[str, Mapping[str, object]] | Sequence[str] | None = None,
    config: Mapping[str, object] | None = None,
    optional: bool = False,
) -> Callable[[TaskFunction], Task]:
    """Declare a language model task. ``model`` is stored in the task config."""
    merged: dict[str, object] = dict(config or {})
    if model is not None:
        merged["model"] = model
    return task(
        id=id,
        kind="llm",
        retries=retries,
        start_to_close=start_to_close,
        heartbeat=heartbeat,
        idempotency=idempotency,
        idempotency_key=idempotency_key,
        outputs=outputs,
        config=merged or None,
        optional=optional,
    )


def tool_task(
    *,
    idempotency: IdempotencyMode,
    id: str | None = None,
    tool: str | None = None,
    retries: int | RetryPolicy | None = None,
    start_to_close: DurationLike | None = None,
    heartbeat: DurationLike | None = None,
    idempotency_key: str | None = None,
    outputs: Mapping[str, Mapping[str, object]] | Sequence[str] | None = None,
    config: Mapping[str, object] | None = None,
    optional: bool = False,
    tls: ClientTLS | None = None,
    assertion: CallerAssertion | None = None,
) -> Callable[[TaskFunction], Task]:
    """Declare a tool task. Tools have side effects, so idempotency is required.

    ``tls`` makes every request of the call present a client certificate and
    trust only a CA bundle (mutual TLS). It names files mounted from secrets
    on the worker, relative to ``AJS_SECRETS_DIR``; only the names go into
    the job spec. The tool's URL must be https.

    ``assertion`` (needs ``tls``) adds a fresh signed caller assertion to
    every request, as ``Authorization: Bearer``; see
    :class:`~ajs.serviceauth.CallerAssertion`.
    """
    merged: dict[str, object] = dict(config or {})
    if tool is not None:
        merged["tool"] = tool
    if tls is not None:
        merged["tls"] = tls.to_config()
    if assertion is not None:
        merged["assertion"] = assertion.to_config()
    return task(
        id=id,
        kind="tool",
        retries=retries,
        start_to_close=start_to_close,
        heartbeat=heartbeat,
        idempotency=idempotency,
        idempotency_key=idempotency_key,
        outputs=outputs,
        config=merged or None,
        optional=optional,
    )


def approval(
    task_id: str,
    *,
    message: str,
    wait: DurationLike | None = None,
    on_timeout: Literal["approve", "reject"] | None = None,
) -> Task:
    """Declare a human approval step.

    The run waits for a decision (``RunService.Approve`` or ``Reject``, which
    need the ``approve`` scope), up to ``wait`` when given. Without a decision
    by then the outcome is ``on_timeout``: ``"reject"`` (the default) or
    ``"approve"``. The task's outputs are ``approved`` (boolean),
    ``comment`` (string), ``decided_by`` (the deciding token's name, or
    ``"timeout"``) and ``decided_at``; branch on them with
    ``node.when("approved", is_true=True)``. Arguments passed to it in the
    job body are shown to the approver.
    """
    config: dict[str, object] = {"message": message}
    if on_timeout is not None:
        if on_timeout not in ("approve", "reject"):
            raise SpecError([f"approval {task_id!r}: on_timeout must be 'approve' or 'reject'"])
        config["on_timeout"] = on_timeout
    return Task(
        None,
        task_id=task_id,
        kind="approval",
        approval_wait=wait,
        config=config,
    )


def wait_for_event(
    name: str,
    *,
    timeout: DurationLike,
    accept_since: DurationLike | None = None,
    task_id: str | None = None,
) -> Task:
    """Declare a step that waits for a named event.

    The run waits until an event called ``name`` is sent to the API
    (``RunService.SendEvent`` or the job's event webhook), up to ``timeout``;
    without one the task fails with ``EventNotReceived``. An event stored up
    to ``accept_since`` before the step starts also counts (at most 20 days).
    The task's outputs are ``event_id`` (string), ``received_at`` (string) and
    ``body`` (the event's JSON body): bind one with ``node.output("body")``.
    The task id defaults to ``name``.
    """
    return Task(
        None,
        task_id=task_id if task_id is not None else name,
        kind="event",
        event_wait=timeout,
        config={"name": name},
        accept_since=accept_since,
    )


@overload
def job(fn: Callable[[], object], /) -> Job: ...
@overload
def job(
    *,
    name: str | None = None,
    description: str = "",
    input_schema: Mapping[str, object] | None = None,
    schedule: Schedule | str | None = None,
    run_timeout: DurationLike | None = None,
    late_after: DurationLike | None = None,
) -> Callable[[Callable[[], object]], Job]: ...
def job(
    fn: Callable[[], object] | None = None,
    /,
    *,
    name: str | None = None,
    description: str = "",
    input_schema: Mapping[str, object] | None = None,
    schedule: Schedule | str | None = None,
    run_timeout: DurationLike | None = None,
    late_after: DurationLike | None = None,
) -> Job | Callable[[Callable[[], object]], Job]:
    """Declare a job. The decorated function's body declares its tasks.

    ``run_timeout`` bounds a run's wall time; when it passes, running tasks
    are cancelled and the run fails. ``late_after`` flags a run that is
    still running this long after its reference time (the scheduled time for a
    scheduled run, its start otherwise); the run keeps going. It must be
    positive and shorter than ``run_timeout``.
    """

    def wrap(f: Callable[[], object]) -> Job:
        return Job(
            f,
            name=name if name is not None else f.__name__,
            description=description,
            input_schema=input_schema,
            schedule=Schedule(schedule) if isinstance(schedule, str) else schedule,
            run_timeout=run_timeout,
            late_after=late_after,
        )

    if fn is not None:
        return wrap(fn)
    return wrap
