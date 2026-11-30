"""A fake Slack incoming-webhook server for the compose end-to-end suite.
Standard library only.

    python3 -I deploy/fake_slack.py   # listens on 0.0.0.0:$PORT (8098)

- ``POST /services/...`` stores ``{"path", "body"}`` and answers 200 ``ok``.
- ``GET /messages`` returns ``{"messages": [...]}`` in arrival order.
- ``GET /healthz`` is 200.

State is in memory. Synthetic data only.
"""

from __future__ import annotations

import json
import os
import sys
import threading
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

MAX_BODY = 64 * 1024


class Inbox:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._messages: list[dict[str, Any]] = []

    def add(self, path: str, body: Any) -> None:
        with self._lock:
            self._messages.append({"path": path, "body": body})

    def snapshot(self) -> list[dict[str, Any]]:
        with self._lock:
            return list(self._messages)


def make_handler(inbox: Inbox) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        def _reply(self, status: int, data: bytes, content_type: str) -> None:
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self) -> None:
            if self.path == "/healthz":
                self._reply(HTTPStatus.OK, b"ok", "text/plain")
            elif self.path == "/messages":
                data = json.dumps({"messages": inbox.snapshot()}).encode()
                self._reply(HTTPStatus.OK, data, "application/json")
            else:
                self._reply(HTTPStatus.NOT_FOUND, b"not found", "text/plain")

        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length") or 0)
            if not self.path.startswith("/services/") or length > MAX_BODY:
                self._reply(HTTPStatus.NOT_FOUND, b"not found", "text/plain")
                return
            raw = self.rfile.read(length)
            try:
                body: Any = json.loads(raw or b"{}")
            except ValueError:
                self._reply(HTTPStatus.BAD_REQUEST, b"invalid_payload", "text/plain")
                return
            inbox.add(self.path, body)
            self._reply(HTTPStatus.OK, b"ok", "text/plain")

        def log_message(self, format: str, *args: Any) -> None:
            return  # bodies and paths stay out of the logs

    return Handler


def main() -> int:
    port = int(os.environ.get("PORT", "8098"))
    server = ThreadingHTTPServer(("0.0.0.0", port), make_handler(Inbox()))
    print(f"fake slack listening on :{port}", file=sys.stderr, flush=True)
    server.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
