import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlparse
import socket


def database_reachable(url: str) -> bool:
    if not url:
        return False
    parsed = urlparse(url)
    host = parsed.hostname or "localhost"
    port = parsed.port or 5432
    try:
        with socket.create_connection((host, port), timeout=2):
            return True
    except OSError:
        return False


class Handler(BaseHTTPRequestHandler):
    def _send(self, code: int, body: str, content_type: str = "text/plain; charset=utf-8") -> None:
        data = body.encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self) -> None:
        if self.path in ("/health", "/healthz"):
            if database_reachable(os.environ.get("DATABASE_URL", "")):
                self._send(200, "ok\n")
            else:
                self._send(503, "database unavailable\n")
            return
        if self.path == "/":
            connected = database_reachable(os.environ.get("DATABASE_URL", ""))
            self._send(200, "Flotilla dogfood demo. database=" + ("connected" if connected else "unavailable") + "\n")
            return
        self._send(404, "not found\n")


if __name__ == "__main__":
    port = int(os.environ.get("PORT", "8080"))
    HTTPServer(("0.0.0.0", port), Handler).serve_forever()
