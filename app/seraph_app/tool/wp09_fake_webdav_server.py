#!/usr/bin/env python3
"""Local, non-paid WebDAV Space for the WP09 quickstart §5 target runs.

It implements only the operations used by ChatImageView Save: atomic
create-only PUT, PROPFIND size verification, GET reopening and DELETE cleanup.
The collision Space starts with an occupied generated-image name, the
read-only Space rejects writes, and the mismatch Space reports a wrong size so
the app's cleanup path can be observed. No Seraph or model provider is called.
"""

from __future__ import annotations

import argparse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Lock
from urllib.parse import unquote, urlsplit
from xml.sax.saxutils import escape

BASE_NAME = "generated-20261221-180411-12345678.png"
COLLISION_PATH = f"/dav/p/space-collision/Photos/{BASE_NAME}"
ORIGINAL_BYTES = b"original-image-must-survive"


class FakeSpace:
    def __init__(self) -> None:
        self._files: dict[str, bytes] = {}
        self._lock = Lock()
        self.reset()

    def reset(self) -> None:
        with self._lock:
            self._files = {COLLISION_PATH: ORIGINAL_BYTES}

    def path(self, handler: BaseHTTPRequestHandler) -> str:
        path = unquote(urlsplit(handler.path).path)
        # webdav_client reads file props with a trailing slash; the gateway
        # treats that exactly like the same file path without it.
        return path.rstrip("/") or "/"

    def get(self, path: str) -> bytes | None:
        with self._lock:
            return self._files.get(path)

    def put(self, path: str, data: bytes, create_only: bool) -> int:
        with self._lock:
            if path.startswith("/dav/p/space-readonly/"):
                return 403
            if create_only and path in self._files:
                return 412
            self._files[path] = data
            return 201

    def delete(self, path: str) -> int:
        with self._lock:
            if path not in self._files:
                return 404
            del self._files[path]
            return 204

    def propfind(self, path: str) -> tuple[int, bytes]:
        data = self.get(path)
        if data is None:
            return 404, b""
        reported_size = len(data)
        if path.startswith("/dav/p/space-mismatch/"):
            reported_size = max(0, reported_size - 1)
        name = path.rsplit("/", 1)[-1]
        body = f"""<?xml version="1.0" encoding="utf-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response>
    <d:href>{escape(path)}</d:href>
    <d:propstat>
      <d:prop>
        <d:displayname>{escape(name)}</d:displayname>
        <d:getcontentlength>{reported_size}</d:getcontentlength>
        <d:getcontenttype>image/png</d:getcontenttype>
        <d:resourcetype/>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>
""".encode()
        return 207, body


SPACE = FakeSpace()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, format: str, *args: object) -> None:
        print(f"fake-webdav {self.command} {self.path} -> {format % args}", flush=True)

    def _cors(self) -> None:
        origin = self.headers.get("Origin")
        if origin is None:
            self.send_header("Access-Control-Allow-Origin", "*")
        else:
            # webdav_client enables withCredentials for PROPFIND. Browsers
            # reject a wildcard origin for credentialed CORS requests.
            self.send_header("Access-Control-Allow-Origin", origin)
            self.send_header("Access-Control-Allow-Credentials", "true")
            self.send_header("Vary", "Origin")
        self.send_header("Access-Control-Allow-Private-Network", "true")
        self.send_header(
            "Access-Control-Allow-Methods", "GET, PUT, PROPFIND, DELETE, POST, OPTIONS"
        )
        self.send_header(
            "Access-Control-Allow-Headers",
            "Authorization, Content-Type, If-None-Match, Depth, Accept, Accept-Charset, "
            "Accept-Encoding, X-Requested-With",
        )

    def _respond(self, status: int, body: bytes = b"", content_type: str = "application/octet-stream") -> None:
        self.send_response(status)
        self._cors()
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if body:
            self.wfile.write(body)

    def _body(self) -> bytes:
        return self.rfile.read(int(self.headers.get("Content-Length", "0")))

    def do_OPTIONS(self) -> None:
        self._respond(204)

    def do_POST(self) -> None:
        self._body()
        if SPACE.path(self) == "/__reset":
            SPACE.reset()
            self._respond(204)
            return
        self._respond(404)

    def do_PUT(self) -> None:
        data = self._body()
        status = SPACE.put(
            SPACE.path(self), data, create_only=self.headers.get("If-None-Match") == "*"
        )
        self._respond(status)

    def do_PROPFIND(self) -> None:
        self._body()
        status, body = SPACE.propfind(SPACE.path(self))
        self._respond(status, body, "application/xml; charset=utf-8")

    def do_GET(self) -> None:
        data = SPACE.get(SPACE.path(self))
        if data is None:
            self._respond(404)
            return
        self._respond(200, data, "image/png")

    def do_DELETE(self) -> None:
        self._respond(SPACE.delete(SPACE.path(self)))


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=18080)
    args = parser.parse_args()
    server = ThreadingHTTPServer((args.host, args.port), Handler)
    print(f"WP09 fake WebDAV listening on http://{args.host}:{args.port}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
