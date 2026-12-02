"""JSON over HTTP for model providers and tools, with safe errors.

Every failure becomes a :class:`~ajs.errors.SafeError` built outside the
``except`` block, so neither its message nor its ``__cause__`` /
``__context__`` carries a response body, a URL or a header.

Redirects are never followed. urllib would follow a 301, 302 or 303 answer
to a POST with a GET that keeps every header but the content ones, to any
origin and from https to http, so credentials (``headers_from_env``, a
caller assertion) would reach a server nobody declared. A 3xx answer fails
the call instead, without retries.
"""

from __future__ import annotations

import contextlib
import email.message
import email.utils
import http.client
import json
import ssl
import time
import urllib.error
import urllib.request
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from typing import IO, Any, Final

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
    with contextlib.suppress(ValueError):
        return max(float(value), 0.0)
    try:
        when = email.utils.parsedate_to_datetime(value)
    except (TypeError, ValueError):
        return None
    return max(when.timestamp() - time.time(), 0.0)


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """Refuses every redirect: the 3xx answer surfaces as an HTTPError."""

    def redirect_request(
        self,
        req: urllib.request.Request,
        fp: IO[bytes],
        code: int,
        msg: str,
        headers: email.message.Message,
        newurl: str,
    ) -> urllib.request.Request | None:
        return None


def _opener(ssl_context: ssl.SSLContext | None) -> urllib.request.OpenerDirector:
    handlers: list[urllib.request.BaseHandler] = [_NoRedirect()]
    if ssl_context is not None:
        handlers.append(urllib.request.HTTPSHandler(context=ssl_context))
    return urllib.request.build_opener(*handlers)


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
    method: str = "POST",
    accept_event: Callable[[Any], bool] | None = None,
    ssl_context: ssl.SSLContext | None = None,
) -> Response:
    """Send ``body`` as JSON with ``method`` and return the 2xx response.

    When the response is a server-sent event stream and ``accept_event`` is
    given, events are read as they arrive and the first one whose JSON data
    ``accept_event`` accepts becomes the response body; the stream is closed
    then, so a server that keeps it open does not cause a timeout.

    ``ssl_context`` replaces the default TLS settings of an https URL, for
    example to present a client certificate.

    429 raises :class:`RateLimited`; other statuses, timeouts and transport
    errors raise what ``error`` (or ``timeout_error``) builds. 5xx, 408 and
    transport errors are retryable; other 4xx and every 3xx (redirects are
    never followed) are not.
    """
    data = json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    req = urllib.request.Request(url, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    for k, v in headers.items():
        req.add_header(k, v)
    failure: SafeError | None = None
    resp: Response | None = None
    try:
        # The URL comes from the deployment's configuration.
        with _opener(ssl_context).open(req, timeout=timeout) as r:
            hdrs = dict(r.headers.items())
            ctype = {k.lower(): v for k, v in hdrs.items()}.get("content-type", "")
            if accept_event is not None and "text/event-stream" in ctype:
                event = _read_event(r, accept_event)
                hdrs = {k: v for k, v in hdrs.items() if k.lower() != "content-type"}
                hdrs["Content-Type"] = "application/json"
                resp = Response(r.status, hdrs, event)
            else:
                raw = r.read(MAX_RESPONSE_BYTES + 1)
                resp = Response(r.status, hdrs, raw)
    except urllib.error.HTTPError as e:
        status, hdrs = e.code, dict(e.headers.items()) if e.headers else {}
        e.close()
        failure = _status_error(status, hdrs, source, error, request_id_headers)
    except TimeoutError:
        failure = (timeout_error or error)("timed out", None, True)
    except urllib.error.URLError as e:
        if isinstance(e.reason, TimeoutError):
            failure = (timeout_error or error)("timed out", None, True)
        elif isinstance(e.reason, ssl.SSLError):
            # An untrusted server certificate or a refused client one.
            failure = error("TLS handshake failed", None, True)
        else:
            failure = error("connection failed", None, True)
    except ssl.SSLError:
        # With TLS 1.3 a refused client certificate shows up on the first read.
        failure = error("TLS handshake failed", None, True)
    except OSError:
        failure = error("connection failed", None, True)
    except http.client.HTTPException:
        # A malformed status line or a cut-off body; these exceptions carry
        # raw response text, so only a fixed description goes on.
        failure = error("invalid HTTP response", None, True)
    except UnicodeError:
        failure = error("invalid HTTP response", None, True)
    if failure is not None:
        raise failure
    assert resp is not None
    if len(resp.body) > MAX_RESPONSE_BYTES:
        raise error("response too large", resp.status, False)
    return resp


def _read_event(stream: Any, accept: Callable[[Any], bool]) -> bytes:
    """Read server-sent events until one's JSON data is accepted; return
    that JSON. Returns b"" when the stream ends first, and stops after
    MAX_RESPONSE_BYTES."""
    data: list[str] = []
    total = 0
    while total <= MAX_RESPONSE_BYTES:
        line = stream.readline(MAX_RESPONSE_BYTES + 1)
        if not line:
            break
        total += len(line)
        text = line.decode("utf-8", errors="replace").rstrip("\r\n")
        if text.startswith("data:"):
            data.append(text[5:].lstrip(" "))
            continue
        if text or not data:
            continue  # other fields (event:, id:), or a blank line between events
        payload = "\n".join(data)
        data = []
        try:
            msg = json.loads(payload)
        except ValueError:
            continue
        if accept(msg):
            return payload.encode("utf-8")
    if data:  # a last event without the blank line that ends it
        payload = "\n".join(data)
        with contextlib.suppress(ValueError):
            if accept(json.loads(payload)):
                return payload.encode("utf-8")
    return b""


def _status_error(
    status: int,
    headers: Mapping[str, str],
    source: str,
    error: ErrorFactory,
    id_headers: tuple[str, ...],
) -> SafeError:
    if 300 <= status < 400:
        # Never followed; the Location is not repeated.
        return error("redirect refused", status, False)
    if status == 429:
        return RateLimited(
            source,
            "rate limited",
            status=status,
            request_id=request_id(headers, *id_headers),
            retry_after=retry_after(headers),
        )
    retryable = status >= 500 or status == 408
    return error("request failed", status, retryable)
