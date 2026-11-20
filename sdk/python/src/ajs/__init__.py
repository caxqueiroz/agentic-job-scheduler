"""Python SDK for the Agentic Job Scheduler.

Define a job with ``@job`` and ``@task``, wire tasks with ``>>`` and
``<<``, and turn a module into a job spec with ``ajs.build(module)``.
"""

from ajs.builder import build, build_all, jobs_in, spec_from_job
from ajs.definition import (
    Branch,
    Job,
    JobInput,
    OutputRef,
    OverlapPolicy,
    RetryPolicy,
    Schedule,
    Task,
    TaskNode,
    approval,
    job,
    job_input,
    llm_task,
    task,
    tool_task,
)
from ajs.errors import SpecError
from ajs.spec import JobSpec, compute_version

__all__ = [
    "Branch",
    "Job",
    "JobInput",
    "JobSpec",
    "OutputRef",
    "OverlapPolicy",
    "RetryPolicy",
    "Schedule",
    "SpecError",
    "Task",
    "TaskNode",
    "__version__",
    "approval",
    "build",
    "build_all",
    "compute_version",
    "job",
    "job_input",
    "jobs_in",
    "llm_task",
    "spec_from_job",
    "task",
    "tool_task",
]

__version__ = "0.0.0"
