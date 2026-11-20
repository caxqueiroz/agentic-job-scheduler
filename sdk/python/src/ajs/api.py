"""A small client for the scheduler's Connect-RPC API (JSON over HTTP).

It uses only the standard library. The token is sent in the Authorization
header and never logged.
"""

from __future__ import annotations

import json
import urllib.error
import urllib.request
from collections.abc import Callable, Mapping
from typing import Any, Final, Protocol

DEFAULT_TIMEOUT: Final = 5.0

#: HTTP statuses worth retrying: the request may succeed later.
RETRYABLE_STATUSES: Final = frozenset({408, 429})


class APIError(Exception):
    """A failed API call. ``permanent`` errors will fail again if retried."""

    def __init__(self, message: str, *, status: int | None = None, code: str = "") -> None:
        super().__init__(message)
        self.status = status
        self.code = code

    @property
    def permanent(self) -> bool:
        if self.status is None or self.status in RETRYABLE_STATUSES:
            return False
        return 400 <= self.status < 500


class Response(Protocol):
    """What ``urllib.request.urlopen`` returns, as far as the client uses it."""

    def read(self) -> bytes: ...

    def close(self) -> None: ...


type Opener = Callable[[urllib.request.Request, float], Response]


def _urlopen(req: urllib.request.Request, timeout: float) -> Response:
    # The URL comes from the worker's configuration (AJS_API_URL).
    resp: Response = urllib.request.urlopen(req, timeout=timeout)
    return resp


class Client:
    """Calls procedures of the API at ``base_url`` with a bearer token."""

    def __init__(
        self,
        base_url: str,
        token: str,
        *,
        timeout: float = DEFAULT_TIMEOUT,
        opener: Opener = _urlopen,
    ) -> None:
        if not base_url.startswith(("http://", "https://")):
            raise ValueError("the API URL must start with http:// or https://")
        self._base = base_url.rstrip("/")
        self._token = token
        self.timeout = timeout
        self._open = opener

    def __repr__(self) -> str:
        return f"Client({self._base!r})"

    def call(self, procedure: str, body: Mapping[str, Any]) -> dict[str, Any]:
        """Call ``procedure`` (e.g. ``ajs.v1.WorkerService/GetTaskQueue``)."""
        req = urllib.request.Request(
            f"{self._base}/{procedure}",
            data=json.dumps(body).encode("utf-8"),
            method="POST",
            headers={
                "Content-Type": "application/json",
                "Authorization": f"Bearer {self._token}",
            },
        )
        try:
            resp = self._open(req, self.timeout)
            try:
                raw = resp.read()
            finally:
                resp.close()
        except urllib.error.HTTPError as exc:
            code, message = _connect_error(exc)
            raise APIError(
                f"{procedure}: HTTP {exc.code} {code}: {message}", status=exc.code, code=code
            ) from None
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            raise APIError(f"{procedure}: {exc}") from None
        if not raw:
            return {}
        try:
            out = json.loads(raw)
        except ValueError as exc:
            raise APIError(f"{procedure}: invalid JSON response: {exc}") from None
        if not isinstance(out, dict):
            raise APIError(f"{procedure}: response is not a JSON object")
        return out

    def get_task_queue(self, job_name: str) -> str:
        out = self.call("ajs.v1.WorkerService/GetTaskQueue", {"jobName": job_name})
        queue = out.get("taskQueue")
        if not isinstance(queue, str) or not queue:
            raise APIError("ajs.v1.WorkerService/GetTaskQueue: no task queue in the response")
        return queue


def _connect_error(exc: urllib.error.HTTPError) -> tuple[str, str]:
    """Return the Connect error code and message of a failed call."""
    try:
        body = json.loads(exc.read() or b"{}")
    except (ValueError, OSError):
        return "", exc.reason if isinstance(exc.reason, str) else ""
    if not isinstance(body, dict):
        return "", ""
    return str(body.get("code", "")), str(body.get("message", ""))
