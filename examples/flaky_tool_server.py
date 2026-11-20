"""A synthetic inventory tool for ``examples/flaky.py``. Standard library only.

    python3 -I examples/flaky_tool_server.py   # listens on 0.0.0.0:$PORT (8099)

- ``POST /lookup`` takes ``{"sku", "quantity", "fail_first", "mode"}`` and the
  ``Idempotency-Key`` header. It counts calls per key. With ``mode: "flaky"``
  the first ``fail_first`` calls of a key answer 503; later ones answer 200
  with ``{"sku", "available", "calls"}``. With ``mode: "broken"`` every call
  answers 503 until the SKU is healed.
- ``POST /heal`` with ``{"sku": ...}`` heals that SKU: its broken lookups
  succeed from then on.
- ``GET /calls`` returns ``{"calls": {key: count}}``; ``GET /healthz`` is 200.

It keeps its state in memory and never logs request bodies.
"""

from __future__ import annotations

import json
import os
import sys
import threading
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

AVAILABLE = 7
MAX_BODY = 64 * 1024


class Inventory:
    """The tool's state: calls per idempotency key and healed SKUs."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self.calls: dict[str, int] = {}
        self.healed: set[str] = set()

    def lookup(self, key: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        """Return the HTTP status and body of one lookup call."""
        sku = str(args.get("sku", ""))
        with self._lock:
            n = self.calls.get(key, 0) + 1
            self.calls[key] = n
            healed = sku in self.healed
        if args.get("mode") == "broken" and not healed:
            return HTTPStatus.SERVICE_UNAVAILABLE, {"error": "synthetic inventory outage"}
        fail_first = args.get("fail_first", 0)
        if isinstance(fail_first, int) and n <= fail_first:
            return HTTPStatus.SERVICE_UNAVAILABLE, {"error": "synthetic inventory hiccup"}
        return HTTPStatus.OK, {"sku": sku, "available": AVAILABLE, "calls": n}

    def heal(self, sku: str) -> None:
        with self._lock:
            self.healed.add(sku)

    def snapshot(self) -> dict[str, int]:
        with self._lock:
            return dict(self.calls)


def make_handler(inventory: Inventory) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        def _reply(self, status: int, body: dict[str, Any]) -> None:
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def _body(self) -> dict[str, Any] | None:
            length = int(self.headers.get("Content-Length") or 0)
            if length > MAX_BODY:
                return None
            try:
                body = json.loads(self.rfile.read(length) or b"{}")
            except ValueError:
                return None
            return body if isinstance(body, dict) else None

        def do_POST(self) -> None:
            body = self._body()
            if body is None:
                self._reply(HTTPStatus.BAD_REQUEST, {"error": "want a JSON object"})
                return
            if self.path == "/lookup":
                key = self.headers.get("Idempotency-Key", "")
                if not key:
                    self._reply(HTTPStatus.BAD_REQUEST, {"error": "missing Idempotency-Key"})
                    return
                status, reply = inventory.lookup(key, body)
                self._reply(status, reply)
            elif self.path == "/heal":
                sku = body.get("sku")
                if not isinstance(sku, str) or not sku:
                    self._reply(HTTPStatus.BAD_REQUEST, {"error": "want a sku"})
                    return
                inventory.heal(sku)
                self._reply(HTTPStatus.OK, {"healed": sku})
            else:
                self._reply(HTTPStatus.NOT_FOUND, {"error": "not found"})

        def do_GET(self) -> None:
            if self.path == "/calls":
                self._reply(HTTPStatus.OK, {"calls": inventory.snapshot()})
            elif self.path == "/healthz":
                self._reply(HTTPStatus.OK, {"ok": True})
            else:
                self._reply(HTTPStatus.NOT_FOUND, {"error": "not found"})

        def log_message(self, format: str, *args: Any) -> None:
            # One line per request, without bodies or headers.
            sys.stderr.write(f"{self.command} {self.path.split('?')[0]}\n")

    return Handler


def serve(host: str = "0.0.0.0", port: int = 8099) -> ThreadingHTTPServer:
    """Return a server for a new inventory; call ``serve_forever`` on it."""
    return ThreadingHTTPServer((host, port), make_handler(Inventory()))


def main() -> int:
    server = serve(port=int(os.environ.get("PORT", "8099")))
    print(f"flaky inventory tool on port {server.server_address[1]}", file=sys.stderr)
    server.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
