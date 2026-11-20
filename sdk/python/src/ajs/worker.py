"""Placeholder task worker.

It logs that it started and waits until it is told to stop. A later ticket
replaces it with a Temporal worker that runs job task functions as activities.
"""

from __future__ import annotations

import json
import logging
import os
import signal
import sys
import threading
from types import FrameType

from ajs import __version__

SERVICE = "python-worker"


class JSONFormatter(logging.Formatter):
    """Formats records as one JSON object per line, like the Go services."""

    def format(self, record: logging.LogRecord) -> str:
        entry: dict[str, object] = {
            "time": self.formatTime(record, "%Y-%m-%dT%H:%M:%S%z"),
            "level": record.levelname,
            "msg": record.getMessage(),
            "service": SERVICE,
        }
        extra = getattr(record, "fields", None)
        if isinstance(extra, dict):
            entry.update(extra)
        return json.dumps(entry)


def configure_logging(level: str | None = None) -> logging.Logger:
    """Return the worker logger writing JSON lines to stdout."""
    logger = logging.getLogger("ajs.worker")
    logger.handlers.clear()
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(JSONFormatter())
    logger.addHandler(handler)
    logger.setLevel((level or "INFO").upper())
    logger.propagate = False
    return logger


def run(stop: threading.Event, logger: logging.Logger) -> int:
    """Log start, block until stop is set, log stop. Returns the exit code."""
    task_queue = os.environ.get("AJS_TASK_QUEUE", "ajs-default")
    logger.info("starting", extra={"fields": {"version": __version__, "task_queue": task_queue}})
    stop.wait()
    logger.info("stopped")
    return 0


def main() -> int:
    logger = configure_logging(os.environ.get("LOG_LEVEL"))
    stop = threading.Event()

    def handle(signum: int, _frame: FrameType | None) -> None:
        logger.info("shutting down", extra={"fields": {"signal": signal.Signals(signum).name}})
        stop.set()

    signal.signal(signal.SIGINT, handle)
    signal.signal(signal.SIGTERM, handle)
    return run(stop, logger)


if __name__ == "__main__":
    sys.exit(main())
