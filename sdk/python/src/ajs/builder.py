"""Build job specs from Python modules.

Building is pure: it never runs task functions, opens network connections or
writes files. It runs each job body to record the graph, then validates it.
"""

from __future__ import annotations

from types import ModuleType

from ajs.compiler import compile_definition
from ajs.definition import Job, run_body
from ajs.errors import SpecError
from ajs.spec import JobSpec, compute_version


def jobs_in(module: ModuleType) -> list[Job]:
    """Return the jobs defined in ``module`` (not imported into it), by name."""
    found = [
        value
        for value in vars(module).values()
        if isinstance(value, Job) and getattr(value.fn, "__module__", None) == module.__name__
    ]
    return sorted(found, key=lambda j: str(j.name))


def spec_from_job(job: Job) -> JobSpec:
    """Build the spec of one job."""
    if not isinstance(job, Job):
        raise SpecError([f"{job!r} is not a job; decorate the function with @ajs.job"])
    document = compile_definition(run_body(job))
    return JobSpec(document=document, version=compute_version(document))


def build_all(module: ModuleType) -> list[JobSpec]:
    """Build every job defined in ``module``, sorted by name."""
    jobs = jobs_in(module)
    names = [j.name for j in jobs]
    duplicates = sorted({n for n in names if names.count(n) > 1}, key=str)
    if duplicates:
        raise SpecError(
            [f"module {module.__name__!r} defines job {n!r} more than once" for n in duplicates]
        )
    return [spec_from_job(j) for j in jobs]


def build(module: ModuleType, job: str | None = None) -> JobSpec:
    """Build the spec of the job in ``module``.

    When the module defines several jobs, ``job`` names the one to build.
    """
    if not isinstance(module, ModuleType):
        raise SpecError([f"ajs.build takes a module, got {type(module).__name__}"])
    jobs = jobs_in(module)
    if job is not None:
        jobs = [j for j in jobs if j.name == job]
        if not jobs:
            raise SpecError([f"module {module.__name__!r} has no job named {job!r}"])
    if not jobs:
        raise SpecError([f"module {module.__name__!r} defines no job; decorate one with @ajs.job"])
    if len(jobs) > 1:
        names = ", ".join(repr(j.name) for j in jobs)
        raise SpecError(
            [f"module {module.__name__!r} defines several jobs ({names}); pass job=<name>"]
        )
    return spec_from_job(jobs[0])
