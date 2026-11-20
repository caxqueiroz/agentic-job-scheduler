"""JSON over HTTP for model providers and tools, with safe errors.

Every failure becomes a :class:`~ajs.errors.SafeError` built outside the
``except`` block, so neither its message nor its ``__cause__`` /
``__context__`` carries a response body, a URL or a header.
"""

from __future__ import annotations

import email.utils
import json
import socket
import time
import urllib.error
import urllib.request
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from typing import Any, Final

from .errors import RateLimited, SafeError

#: Responses larger than this are refused.
MAX_RESPONSE_BYTES: Final = 8 * 1024 * 1024

#: Builds the error for a failure: (description, status, retryable) -> error.
ErrorFactory = Callable[[str, int | None, bool], SafeError]


@dataclass(frozen=True)
class Response:
    status: int
    headers: Mapping[str, str]
    body: bytes

    def json(self) -> Any:
        return json.loads(self.body.decode("utf-8"))


def retry_after(headers: Mapping[str, str]) -> float | None:
    """Read a Retry-After header: seconds, or an HTTP date."""
    value = headers.get("retry-after") or headers.get("Retry-After")
    if not value:
        return None
    value = value.strip()
    try:
        return max(float(value), 0.0)
    except ValueError:
        pass
    try:
        when = email.utils.parsedate_to_datetime(value)
    except (TypeError, ValueError):
        return None
    return max(when.timestamp() - time.time(), 0.0)


def request_id(headers: Mapping[str, str], *names: str) -> str | None:
    lowered = {k.lower(): v for k, v in headers.items()}
    for n in names:
        if n.lower() in lowered:
            return lowered[n.lower()]
    return None


def post_json(
    url: str,
    body: Mapping[str, Any],
    *,
    headers: Mapping[str, str],
    timeout: float,
    source: str,
    error: ErrorFactory,
    timeout_error: ErrorFactory | None = None,
    request_id_headers: tuple[str, ...] = ("x-request-id", "request-id"),
) -> Response:
    """POST ``body`` as JSON and return the 2xx response.

    429 raises :class:`RateLimited`; other statuses, timeouts and transport
    errors raise what ``error`` (or ``timeout_error``) builds. 5xx, 408 and
    transport errors are retryable; other 4xx are not.
    """
    data = json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    req = urllib.request.Request(url, data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    for k, v in headers.items():
        req.add_header(k, v)
    failure: SafeError | None = None
    resp: Response | None = None
    try:
        # The URL comes from the deployment's configuration.
        with urllib.request.urlopen(req, timeout=timeout) as r:
            raw = r.read(MAX_RESPONSE_BYTES + 1)
            resp = Response(r.status, dict(r.headers.items()), raw)
    except urllib.error.HTTPError as e:
        status, hdrs = e.code, dict(e.headers.items()) if e.headers else {}
        e.close()
        failure = _status_error(status, hdrs, source, error, request_id_headers)
    except (TimeoutError, socket.timeout):
        failure = (timeout_error or error)("timed out", None, True)
    except urllib.error.URLError as e:
        timed_out = isinstance(e.reason, TimeoutError | socket.timeout)
        failure = (timeout_error or error)("timed out", None, True) if timed_out else error(
            "connection failed", None, True
        )
    except OSError:
        failure = error("connection failed", None, True)
    if failure is not None:
        raise failure
    assert resp is not None
    if len(resp.body) > MAX_RESPONSE_BYTES:
        raise error("response too large", resp.status, False)
    return resp


def _status_error(
    status: int,
    headers: Mapping[str, str],
    source: str,
    error: ErrorFactory,
    id_headers: tuple[str, ...],
) -> SafeError:
    if status == 429:
        return RateLimited(
            source, "rate limited", status=status, request_id=request_id(headers, *id_headers),
            retry_after=retry_after(headers),
        )
    retryable = status >= 500 or status == 408
    return error("request failed", status, retryable)
