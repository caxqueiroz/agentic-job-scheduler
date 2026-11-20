"""Ship task logs to the API, without ever holding up or failing a task.

Log records written while a task runs are queued in memory, and one sender
thread sends them in batches to ``WorkerService/AppendTaskLogs``. Everything
is bounded:

- the queue holds at most ``max_lines`` lines and ``max_bytes`` bytes; when
  it is full, the oldest lines are dropped and a "dropped N log lines" line
  is sent in their place;
- at most ``max_finished`` ended task attempts keep unsent lines; beyond
  that, the oldest one's lines are dropped. An ended attempt whose lines
  were all dropped is forgotten (its drop count stays in ``dropped_total``),
  so a long API outage never grows the shipper's bookkeeping;
- each request has a timeout, and a failed request is retried with capped
  exponential backoff;
- at the end of a task the worker waits a bounded time for that task's
  lines (:meth:`LogShipper.flush`), and at shutdown a bounded time for all
  of them (:meth:`LogShipper.close`).

Emitting a line only appends to the queue: it never blocks on the network.
"""

from __future__ import annotations

import logging
import threading
import time
from collections import deque
from collections.abc import Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Final, Protocol

from ajs.api import APIError, Client
from ajs.runtime import LogIdentity, current_task_or_none

MAX_MESSAGE_BYTES: Final = 8 * 1024
TRUNCATED: Final = " …[truncated]"
#: Bytes counted per line on top of its message (identity, seq, time, level).
LINE_OVERHEAD: Final = 64

LEVELS: Final = ("debug", "info", "warn", "error")


@dataclass(frozen=True)
class LogLine:
    """One line of a task attempt's log."""

    seq: int
    time: float
    level: str
    message: str


class Transport(Protocol):
    """Sends lines of one task attempt. Raises on failure."""

    def append(self, ident: LogIdentity, lines: Sequence[LogLine]) -> None: ...


class APITransport:
    """Sends lines with ``WorkerService/AppendTaskLogs``."""

    def __init__(self, client: Client) -> None:
        self._client = client

    def append(self, ident: LogIdentity, lines: Sequence[LogLine]) -> None:
        body: dict[str, object] = {
            "runId": ident.run_id,
            "taskId": ident.task_id,
            "attempt": ident.attempt,
            "lines": [
                {
                    "seq": str(line.seq),
                    "time": _rfc3339(line.time),
                    "level": "LOG_LEVEL_" + line.level.upper(),
                    "message": line.message,
                }
                for line in lines
            ],
        }
        if ident.item_index is not None:
            body["itemIndex"] = ident.item_index
        self._client.call("ajs.v1.WorkerService/AppendTaskLogs", body)


def _rfc3339(ts: float) -> str:
    return datetime.fromtimestamp(ts, UTC).isoformat(timespec="microseconds").replace("+00:00", "Z")


def truncate_message(message: str, limit: int = MAX_MESSAGE_BYTES) -> str:
    """Cut ``message`` to at most ``limit`` UTF-8 bytes, marking the cut."""
    data = message.encode("utf-8", errors="replace")
    if len(data) <= limit:
        return message
    keep = limit - len(TRUNCATED.encode("utf-8"))
    return data[:keep].decode("utf-8", errors="ignore") + TRUNCATED


@dataclass
class _Queued:
    order: int
    line: LogLine
    size: int
    #: For a "dropped N log lines" line: N.
    reports_dropped: int = 0


class LogShipper:
    """Queues log lines per task attempt and sends them from one thread."""

    def __init__(
        self,
        transport: Transport,
        *,
        max_lines: int = 10_000,
        max_bytes: int = 8 * 1024 * 1024,
        batch_lines: int = 500,
        batch_bytes: int = 900 * 1024,
        interval: float = 1.0,
        initial_backoff: float = 1.0,
        max_backoff: float = 30.0,
        max_finished: int = 1000,
        logger: logging.Logger | None = None,
    ) -> None:
        self._transport = transport
        self.max_lines = max_lines
        self.max_bytes = max_bytes
        self.batch_lines = batch_lines
        self.batch_bytes = batch_bytes
        self.interval = interval
        self.initial_backoff = initial_backoff
        self.max_backoff = max_backoff
        self.max_finished = max_finished
        self._logger = logger or logging.getLogger("ajs.worker")

        self._cond = threading.Condition()
        self._queues: dict[LogIdentity, deque[_Queued]] = {}
        self._next_seq: dict[LogIdentity, int] = {}
        self._dropped: dict[LogIdentity, int] = {}
        self._inflight: dict[LogIdentity, int] = {}
        #: Ended attempts with unsent lines, oldest first.
        self._finished: dict[LogIdentity, None] = {}
        self._lines = 0
        self._bytes = 0
        self._order = 0
        self._urgent = 0
        self._stopping = False
        self._deadline = 0.0
        self._last_warning = 0.0
        self._thread: threading.Thread | None = None
        #: Lines never sent: dropped from a full queue or refused by the API.
        self.dropped_total = 0

    # ---- producers ---------------------------------------------------------

    def emit(self, ident: LogIdentity, level: str, message: str, at: float | None = None) -> None:
        """Queue one line. Never blocks on the network."""
        if level not in LEVELS:
            level = "info"
        message = truncate_message(message)
        size = len(message.encode("utf-8", errors="replace")) + LINE_OVERHEAD
        with self._cond:
            seq = self._next_seq.get(ident, 0)
            self._next_seq[ident] = seq + 1
            line = LogLine(seq, time.time() if at is None else at, level, message)
            self._queues.setdefault(ident, deque()).append(_Queued(self._order, line, size))
            self._order += 1
            self._lines += 1
            self._bytes += size
            while self._lines > self.max_lines or self._bytes > self.max_bytes:
                self._drop_oldest()
            self._cond.notify_all()

    def flush(self, ident: LogIdentity, timeout: float) -> bool:
        """Wait up to ``timeout`` seconds until ``ident``'s lines are sent.

        Returns False on timeout; the lines stay queued.
        """
        deadline = time.monotonic() + timeout
        with self._cond:
            self._urgent += 1
            self._cond.notify_all()
            try:
                while self._pending(ident) > 0:
                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        return False
                    self._cond.wait(remaining)
                return True
            finally:
                self._urgent -= 1

    def finish(self, ident: LogIdentity) -> None:
        """Forget ``ident`` once its lines are sent (its task has ended)."""
        with self._cond:
            self._finished[ident] = None
            self._forget_if_done(ident)
            while len(self._finished) > self.max_finished:
                if not self._evict_oldest_finished():
                    break

    def tracked(self) -> int:
        """Task attempts the shipper keeps any state for."""
        with self._cond:
            keys = set(self._queues) | set(self._next_seq) | set(self._dropped)
            return len(keys | set(self._inflight) | set(self._finished))

    def pending(self, ident: LogIdentity | None = None) -> int:
        """Lines not sent yet, for one task attempt or in total."""
        with self._cond:
            if ident is not None:
                return self._pending(ident)
            return self._lines + sum(self._inflight.values())

    # ---- lifecycle -----------------------------------------------------------

    def start(self) -> None:
        with self._cond:
            if self._thread is not None:
                return
            self._thread = threading.Thread(target=self._run, name="ajs-log-shipper", daemon=True)
            self._thread.start()

    def close(self, timeout: float = 5.0) -> int:
        """Send what is left for up to ``timeout`` seconds, then stop.

        Returns the number of lines that were never sent (including lines
        dropped earlier).
        """
        with self._cond:
            self._stopping = True
            self._deadline = time.monotonic() + timeout
            self._cond.notify_all()
            thread = self._thread
        if thread is not None:
            thread.join(timeout)
        with self._cond:
            return self.dropped_total + self._lines + sum(self._inflight.values())

    # ---- sender --------------------------------------------------------------

    def _run(self) -> None:
        backoff = 0.0
        while True:
            with self._cond:
                batch = self._next_batch()
            if batch is None:
                return
            ident, items = batch
            error: BaseException | None = None
            try:
                self._transport.append(ident, [i.line for i in items])
            except Exception as exc:
                error = exc
            with self._cond:
                self._inflight[ident] -= len(items)
                if self._inflight[ident] == 0:
                    del self._inflight[ident]
                if error is None:
                    backoff = 0.0
                elif isinstance(error, APIError) and error.permanent:
                    self.dropped_total += len(items)
                    self._warn("the API refused task log lines; they are dropped", error, items)
                else:
                    self._requeue(ident, items)
                    backoff = self._next_backoff(backoff)
                    self._warn("sending task log lines failed; will retry", error, items)
                self._forget_if_done(ident)
                self._cond.notify_all()
                if error is not None and backoff:
                    self._sleep(backoff)

    def _next_backoff(self, current: float) -> float:
        if not current:
            return self.initial_backoff
        return min(self.max_backoff, current * 2)

    def _next_batch(self) -> tuple[LogIdentity, list[_Queued]] | None:
        """Wait for lines (batching for ``interval``) and take one batch.

        Returns None when stopping and done. Called with the lock held.
        """
        while True:
            if self._stopping and (not self._has_work() or self._past_deadline()):
                return None
            if self._has_work():
                break
            self._cond.wait()
        if not (self._urgent or self._stopping):
            end = time.monotonic() + self.interval
            while not (self._urgent or self._stopping):
                remaining = end - time.monotonic()
                if remaining <= 0:
                    break
                self._cond.wait(remaining)
            if self._stopping and self._past_deadline():
                return None
        return self._take_batch()

    def _take_batch(self) -> tuple[LogIdentity, list[_Queued]] | None:
        ident = self._oldest_ident()
        if ident is None:
            return None
        items: list[_Queued] = []
        dropped = self._dropped.pop(ident, 0)
        if dropped:
            seq = self._next_seq.get(ident, 0)
            self._next_seq[ident] = seq + 1
            msg = f"dropped {dropped} log lines: the worker's log buffer was full"
            marker = LogLine(seq, time.time(), "warn", msg)
            items.append(_Queued(-1, marker, len(msg) + LINE_OVERHEAD, dropped))
        q = self._queues.get(ident)
        size = 0
        while q and len(items) < self.batch_lines:
            if items and size + q[0].size > self.batch_bytes:
                break
            item = q.popleft()
            size += item.size
            self._lines -= 1
            self._bytes -= item.size
            items.append(item)
        if q is not None and not q:
            del self._queues[ident]
        self._inflight[ident] = self._inflight.get(ident, 0) + len(items)
        return ident, items

    def _requeue(self, ident: LogIdentity, items: list[_Queued]) -> None:
        q = self._queues.setdefault(ident, deque())
        for item in reversed(items):
            q.appendleft(item)
            self._lines += 1
            self._bytes += item.size
        while self._lines > self.max_lines or self._bytes > self.max_bytes:
            self._drop_oldest()

    def _sleep(self, seconds: float) -> None:
        """Wait ``seconds`` (lock held), or less when the stop deadline passes."""
        end = time.monotonic() + seconds
        while True:
            remaining = end - time.monotonic()
            if self._stopping:
                remaining = min(remaining, self._deadline - time.monotonic())
            if remaining <= 0:
                return
            self._cond.wait(remaining)

    # ---- bookkeeping (lock held) ------------------------------------------------

    def _drop_oldest(self) -> None:
        ident = None
        oldest = None
        for key, q in self._queues.items():
            if q and (oldest is None or q[0].order < oldest):
                ident, oldest = key, q[0].order
        if ident is None:
            return
        q = self._queues[ident]
        item = q.popleft()
        if not q:
            del self._queues[ident]
        self._lines -= 1
        self._bytes -= item.size
        if item.reports_dropped:
            # A requeued "dropped N" line: report its N again later.
            self._dropped[ident] = self._dropped.get(ident, 0) + item.reports_dropped
        else:
            self._dropped[ident] = self._dropped.get(ident, 0) + 1
            self.dropped_total += 1
        self._forget_if_lost(ident)

    def _forget_if_lost(self, ident: LogIdentity) -> None:
        """Forget an ended attempt none of whose lines are left to send.

        Its "dropped N" line is not sent; N stays in ``dropped_total``.
        """
        if ident not in self._finished or self._inflight.get(ident):
            return
        if not self._queues.get(ident):
            self._forget(ident)

    def _evict_oldest_finished(self) -> bool:
        """Drop the unsent lines of the oldest ended attempt not in flight."""
        for ident in self._finished:
            if self._inflight.get(ident):
                continue
            for item in self._queues.pop(ident, deque()):
                self._lines -= 1
                self._bytes -= item.size
                if not item.reports_dropped:
                    self.dropped_total += 1
            self._forget(ident)
            return True
        return False

    def _forget(self, ident: LogIdentity) -> None:
        self._finished.pop(ident, None)
        self._next_seq.pop(ident, None)
        self._dropped.pop(ident, None)
        self._queues.pop(ident, None)

    def _oldest_ident(self) -> LogIdentity | None:
        best = None
        best_order = None
        for key, q in self._queues.items():
            if q and (best_order is None or q[0].order < best_order):
                best, best_order = key, q[0].order
        if best is not None:
            return best
        for key, n in self._dropped.items():
            if n:
                return key
        return None

    def _has_work(self) -> bool:
        return self._lines > 0 or any(self._dropped.values())

    def _past_deadline(self) -> bool:
        return time.monotonic() >= self._deadline

    def _pending(self, ident: LogIdentity) -> int:
        q = self._queues.get(ident)
        marker = 1 if self._dropped.get(ident) else 0
        return (len(q) if q else 0) + self._inflight.get(ident, 0) + marker

    def _forget_if_done(self, ident: LogIdentity) -> None:
        if ident in self._finished and self._pending(ident) == 0:
            self._forget(ident)

    def _warn(self, message: str, error: BaseException, items: list[_Queued]) -> None:
        """Log a shipping problem, at most every 30 seconds, without content."""
        now = time.monotonic()
        if self._last_warning and now - self._last_warning < 30:
            return
        self._last_warning = now
        fields = {"error": str(error), "lines": len(items), "dropped_total": self.dropped_total}
        self._logger.warning(message, extra={"fields": fields})


def level_name(levelno: int) -> str:
    if levelno < logging.INFO:
        return "debug"
    if levelno < logging.WARNING:
        return "info"
    if levelno < logging.ERROR:
        return "warn"
    return "error"


class TaskLogRouter(logging.Handler):
    """Sends records logged while a task runs to that task attempt's log.

    Records logged outside a task, and Temporal's own records, are ignored.
    """

    def __init__(self, shipper: LogShipper) -> None:
        super().__init__()
        self._shipper = shipper

    def emit(self, record: logging.LogRecord) -> None:
        ctx = current_task_or_none()
        if ctx is None or record.name == "temporalio" or record.name.startswith("temporalio."):
            return
        try:
            message = self.format(record)
        except Exception:
            self.handleError(record)
            return
        self._shipper.emit(ctx.log_identity, level_name(record.levelno), message, record.created)
