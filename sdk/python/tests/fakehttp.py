"""A scripted HTTP server on 127.0.0.1 for provider and tool tests.

No test talks to anything but this server: real model APIs and tools are
never called.
"""

from __future__ import annotations

import contextlib
import json
import socket
import ssl
import threading
import time
from collections.abc import Callable, Mapping
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any


@dataclass
class Reply:
    status: int = 200
    body: Any = None  # dict/list -> JSON, str/bytes -> as is
    headers: Mapping[str, str] = field(default_factory=dict)
    delay: float = 0.0
    #: Keep the connection open this long after the body (no Content-Length),
    #: like a server-sent event stream that stays open.
    hold: float = 0.0


@dataclass
class Seen:
    path: str
    headers: dict[str, str]
    body: Any
    method: str = "POST"
    #: Over TLS: the client certificate the caller presented, as
    #: ``ssl.SSLSocket.getpeercert`` returns it.
    peer_cert: Any = None


class FakeServer:
    """Answers requests with ``replies`` in order (the last repeats), or with
    ``handler(seen) -> Reply``. Use as a context manager. With
    ``ssl_context`` it serves https."""

    def __init__(
        self,
        *replies: Reply,
        handler: Callable[[Seen], Reply] | None = None,
        ssl_context: ssl.SSLContext | None = None,
    ) -> None:
        self.replies = list(replies)
        self.handler = handler
        self.seen: list[Seen] = []
        self.tls = ssl_context is not None
        self._lock = threading.Lock()
        outer = self

        class H(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                n = int(self.headers.get("Content-Length") or 0)
                raw = self.rfile.read(n)
                try:
                    body = json.loads(raw) if raw else None
                except ValueError:
                    body = raw
                headers = {k.lower(): v for k, v in self.headers.items()}
                peer = None
                if isinstance(self.connection, ssl.SSLSocket):
                    peer = self.connection.getpeercert()
                seen = Seen(self.path, headers, body, self.command, peer)
                with outer._lock:
                    outer.seen.append(seen)
                    i = len(outer.seen) - 1
                if outer.handler:
                    reply = outer.handler(seen)
                else:
                    reply = outer.replies[min(i, len(outer.replies) - 1)]
                if reply.delay:
                    time.sleep(reply.delay)
                data = reply.body
                if isinstance(data, dict | list):
                    data = json.dumps(data).encode()
                elif isinstance(data, str):
                    data = data.encode()
                elif data is None:
                    data = b""
                try:
                    self.send_response(reply.status)
                    for k, v in reply.headers.items():
                        self.send_header(k, v)
                    if "content-type" not in {k.lower() for k in reply.headers}:
                        self.send_header("Content-Type", "application/json")
                    if not reply.hold:
                        self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    self.wfile.write(data)
                    self.wfile.flush()
                    if reply.hold:
                        time.sleep(reply.hold)
                except (BrokenPipeError, ConnectionResetError):
                    pass

            do_PUT = do_POST
            do_PATCH = do_POST
            # Recorded too, so a test sees a redirect that was followed as a GET.
            do_GET = do_POST

            def log_message(self, *_args: object) -> None:
                return None

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), H)
        self.server.daemon_threads = True
        if ssl_context is not None:
            # The handshake happens on accept; a refused one drops only
            # that connection.
            self.server.socket = ssl_context.wrap_socket(self.server.socket, server_side=True)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    @property
    def url(self) -> str:
        host, port = self.server.server_address[:2]
        scheme = "https" if self.tls else "http"
        return f"{scheme}://{host}:{port}"

    def __enter__(self) -> FakeServer:
        self.thread.start()
        return self

    def __exit__(self, *_exc: object) -> None:
        self.server.shutdown()
        self.server.server_close()


class RawServer:
    """Answers every connection with ``response`` bytes as they are, then
    closes it: for malformed status lines and cut-off bodies."""

    def __init__(self, response: bytes) -> None:
        self.response = response
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(8)
        self.thread = threading.Thread(target=self._serve, daemon=True)
        self._stop = threading.Event()

    @property
    def url(self) -> str:
        host, port = self.sock.getsockname()[:2]
        return f"http://{host}:{port}"

    def _serve(self) -> None:
        while not self._stop.is_set():
            try:
                conn, _ = self.sock.accept()
            except OSError:
                return
            with conn:
                conn.settimeout(2)
                with contextlib.suppress(OSError):
                    conn.recv(65536)
                    conn.sendall(self.response)

    def __enter__(self) -> RawServer:
        self.thread.start()
        return self

    def __exit__(self, *_exc: object) -> None:
        self._stop.set()
        self.sock.close()
