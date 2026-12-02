"""Python SDK for the Agentic Job Scheduler.

Define a job with ``@job`` and ``@task``, wire tasks with ``>>`` and
``<<``, and turn a module into a job spec with ``ajs.build(module)``. While a worker
runs a task, ``ajs.current_task()`` gives its context.
"""

from ajs.builder import build, build_all, jobs_in, spec_from_job
from ajs.clienttls import ClientTLS
from ajs.definition import (
    Branch,
    BusinessDay,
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
    wait_for_event,
)
from ajs.errors import SafeError, SpecError
from ajs.llm import Message, Prompt
from ajs.runtime import TaskContext, current_task
from ajs.serviceauth import CallerAssertion
from ajs.spec import JobSpec, compute_version

__all__ = [
    "Branch",
    "BusinessDay",
    "CallerAssertion",
    "ClientTLS",
    "Job",
    "JobInput",
    "JobSpec",
    "Message",
    "OutputRef",
    "OverlapPolicy",
    "Prompt",
    "RetryPolicy",
    "SafeError",
    "Schedule",
    "SpecError",
    "Task",
    "TaskContext",
    "TaskNode",
    "__version__",
    "approval",
    "build",
    "build_all",
    "compute_version",
    "current_task",
    "job",
    "job_input",
    "jobs_in",
    "llm_task",
    "spec_from_job",
    "task",
    "tool_task",
    "wait_for_event",
]

__version__ = "0.0.0"
