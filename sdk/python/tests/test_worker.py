import io
import json
import logging
import re
import threading

import pytest

import ajs
from ajs import worker


def test_version_is_semver() -> None:
    assert re.fullmatch(r"\d+\.\d+\.\d+", ajs.__version__)


@pytest.mark.parametrize(
    ("env_queue", "want_queue"),
    [(None, "ajs-default"), ("jobs-team-a", "jobs-team-a")],
)
def test_run_logs_start_and_stop(
    monkeypatch: pytest.MonkeyPatch, env_queue: str | None, want_queue: str
) -> None:
    if env_queue is None:
        monkeypatch.delenv("AJS_TASK_QUEUE", raising=False)
    else:
        monkeypatch.setenv("AJS_TASK_QUEUE", env_queue)

    buf = io.StringIO()
    logger = worker.configure_logging("info")
    logger.handlers[0].setStream(buf)  # type: ignore[attr-defined]

    stop = threading.Event()
    stop.set()
    assert worker.run(stop, logger) == 0

    lines = [json.loads(line) for line in buf.getvalue().splitlines()]
    assert [line["msg"] for line in lines] == ["starting", "stopped"]
    assert lines[0]["service"] == "python-worker"
    assert lines[0]["task_queue"] == want_queue
    assert lines[0]["version"] == ajs.__version__


def test_configure_logging_level() -> None:
    logger = worker.configure_logging("debug")
    assert logger.level == logging.DEBUG
