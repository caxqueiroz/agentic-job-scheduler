"""The ``ajs`` command of the Python SDK.

- ``ajs worker <module>`` runs the module's task functions on Temporal.
- ``ajs spec <module> [--job NAME]`` prints a job's spec as JSON, ready to
  deploy.

The Go ``ajs`` command line (deploy, run, status, logs) is a separate tool.
"""

from __future__ import annotations

import argparse
import importlib
import os
import sys
from types import ModuleType
from typing import TextIO

from ajs.builder import build
from ajs.errors import SpecError


def _parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="ajs", description="Agentic Job Scheduler Python SDK")
    commands = parser.add_subparsers(dest="command", required=True)

    worker = commands.add_parser(
        "worker",
        help="run a module's task functions as Temporal activities",
        description="Run the task functions of every job in each MODULE on Temporal.",
    )
    worker.add_argument(
        "module", nargs="+", help="import path of a job module, e.g. jobs.daily; one or more"
    )
    worker.add_argument(
        "--task-queue",
        default="",
        help="poll this task queue for every job instead of asking the API",
    )

    spec = commands.add_parser("spec", help="print a job's spec as JSON")
    spec.add_argument("module", help="import path of the job module")
    spec.add_argument("--job", default=None, help="the job to print, when the module has several")
    return parser


def main(argv: list[str] | None = None, *, stdout: TextIO | None = None) -> int:
    """Run the command line with ``argv`` (default ``sys.argv[1:]``)."""
    args = _parser().parse_args(sys.argv[1:] if argv is None else argv)
    out = sys.stdout if stdout is None else stdout
    if args.command == "spec":
        return _spec(args.module, args.job, out)
    return _worker(args.module, args.task_queue)


def import_job_module(name: str) -> ModuleType:
    """Import the job module, looking in the current directory first."""
    cwd = os.getcwd()
    if cwd not in sys.path:
        sys.path.insert(0, cwd)
    return importlib.import_module(name)


def _spec(module_name: str, job: str | None, out: TextIO) -> int:
    try:
        spec = build(import_job_module(module_name), job)
    except (SpecError, ImportError) as exc:
        print(f"ajs spec: {exc}", file=sys.stderr)
        return 1
    out.write(spec.to_json() + "\n")
    return 0


def _worker(module_names: list[str], task_queue: str) -> int:
    from ajs import worker

    logger = worker.configure_logging(os.environ.get("LOG_LEVEL"))
    try:
        cfg = worker.Config.from_env(
            module_names[0], extra_modules=module_names[1:], task_queue=task_queue
        )
    except ValueError as exc:
        logger.error("invalid configuration", extra={"fields": {"error": str(exc)}})
        return 2
    return worker.run(cfg, logger)


if __name__ == "__main__":
    sys.exit(main())
