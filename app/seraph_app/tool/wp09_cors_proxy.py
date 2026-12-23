#!/usr/bin/env python3
"""Forward WP09 browser requests to the real gateway, adding only CORS headers.

Flutter's web-server device serves the test app from a random localhost port.
The production Flutter app is instead served by the gateway itself, so the dev
gateway's lack of CORS headers otherwise blocks this test harness before any
Save assertion runs. This proxy changes no API/WebDAV status, body, or service
behavior: every non-preflight request is forwarded to the real gateway.
"""

from __future__ import annotations

import argparse
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import sys

METHODS = (
    "GET",
    "HEAD",
    "POST",
    "PUT",
    "DELETE",
    "OPTIONS",
    "PROPFIND",
    "PROPPATCH",
    "MKCOL",
    "COPY",
    "MOVE",
    "LOCK",
    "UNLOCK",
)
ALLOW_HEADERS = (
    "Authorization, Content-Type, If-None-Match, If-Match, If, Lock-Token, "
    "Depth, Destination, Overwrite, Timeout, X-Seraph-User"
)
EXPOSE_HEADERS = "ETag, Lock-Token, Content-Type, Content-Length"
SKIP_REQUEST_HEADERS = {
    "connection",
    "content-length",
    "host",
    "origin",
    "access-control-request-headers",
    "access-control-request-method",
}
SKIP_RESPONSE_HEADERS = {
    "connection",
    "content-length",
    "date",
    "server",
    "transfer-encoding",
    "access-control-allow-origin",
    "access-control-allow-methods",
    "access-control-allow-headers",
    "access-control-expose-headers",
}


class CorsProxyHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    gateway_host: str
    gateway_port: int

    def log_message(self, fmt: str, *args: object) -> None:
        sys.stderr.write("WP09 CORS proxy: " + fmt % args + "\n")

    def _cors_headers(self, allow_headers: str | None = None) -> None:
        # dio's web XHR sends withCredentials, so the wildcard origin is
        # rejected by the browser. Echo the request origin and allow
        # credentials instead; without an Origin header (non-browser caller)
        # keep the wildcard.
        origin = self.headers.get("Origin")
        self.send_header(
            "Access-Control-Allow-Origin", origin if origin else "*"
        )
        if origin:
            self.send_header("Access-Control-Allow-Credentials", "true")
        self.send_header("Access-Control-Allow-Methods", ", ".join(METHODS))
        self.send_header(
            "Access-Control-Allow-Headers", allow_headers or ALLOW_HEADERS
        )
        self.send_header("Access-Control-Expose-Headers", EXPOSE_HEADERS)

    def do_OPTIONS(self) -> None:
        # Browser preflight is harness plumbing, not a Seraph operation. Echo
        # the requested header names: webdav_client adds Accept-Charset and
        # Accept-Encoding, which are easy to omit from a fixed allowlist.
        requested_headers = self.headers.get("Access-Control-Request-Headers")
        sys.stderr.write(
            "WP09 CORS preflight: "
            f"method={self.headers.get('Access-Control-Request-Method')} "
            f"headers={requested_headers} origin={self.headers.get('Origin')}\n"
        )
        self.send_response(204)
        self._cors_headers(requested_headers)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def _forward(self) -> None:
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length) if length else None
        headers = {
            key: value
            for key, value in self.headers.items()
            if key.lower() not in SKIP_REQUEST_HEADERS
        }
        connection = http.client.HTTPConnection(
            self.gateway_host, self.gateway_port, timeout=120
        )
        try:
            connection.request(self.command, self.path, body=body, headers=headers)
            response = connection.getresponse()
            response_body = response.read()
            self.send_response(response.status, response.reason)
            for key, value in response.getheaders():
                if key.lower() not in SKIP_RESPONSE_HEADERS:
                    self.send_header(key, value)
            self._cors_headers()
            self.send_header("Content-Length", str(len(response_body)))
            self.end_headers()
            if self.command != "HEAD" and response_body:
                self.wfile.write(response_body)
        except (OSError, http.client.HTTPException) as error:
            self.send_response(502)
            self._cors_headers()
            message = f"WP09 gateway forwarding failed: {error}".encode()
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Content-Length", str(len(message)))
            self.end_headers()
            self.wfile.write(message)
        finally:
            connection.close()


def _method(handler: type[CorsProxyHandler], name: str) -> None:
    setattr(handler, f"do_{name}", handler._forward)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int, default=18082)
    parser.add_argument("--gateway-host", default="127.0.0.1")
    parser.add_argument("--gateway-port", type=int, default=18080)
    args = parser.parse_args()

    handler = type("ConfiguredCorsProxyHandler", (CorsProxyHandler,), {})
    handler.gateway_host = args.gateway_host
    handler.gateway_port = args.gateway_port
    for method in METHODS:
        if method != "OPTIONS":
            _method(handler, method)

    server = ThreadingHTTPServer(("127.0.0.1", args.port), handler)
    server.daemon_threads = True
    print(
        f"WP09 CORS proxy on 127.0.0.1:{args.port} -> "
        f"{args.gateway_host}:{args.gateway_port}",
        flush=True,
    )
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
