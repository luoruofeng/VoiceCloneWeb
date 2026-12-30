"""Lightweight HTTP/JSON bridge for separate_worker."""

from __future__ import annotations

import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from model_workers.separate_worker.backend import build_backend


def create_server(host: str = "0.0.0.0", port: int = 50053):
    backend = build_backend()

    class Handler(BaseHTTPRequestHandler):
        def _send(self, code: int, payload: dict):
            raw = json.dumps(payload).encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self):
            if self.path == "/health":
                self._send(200, {"ready": True, "model_version": backend.model_version})
                return
            self._send(404, {"error": "not found"})

        def do_POST(self):
            if self.path != "/separate":
                self._send(404, {"error": "not found"})
                return
            length = int(self.headers.get("Content-Length", "0"))
            body = json.loads(self.rfile.read(length) or b"{}")
            try:
                res = backend.separate(body["input_path"], body["out_dir"])
                self._send(200, {"vocals_path": res.vocals_path, "ambient_path": res.ambient_path})
            except Exception as exc:
                self._send(500, {"error": str(exc)})

    return ThreadingHTTPServer((host, port), Handler)


if __name__ == "__main__":
    port = int(os.environ.get("VC_SEPARATE_PORT", "50053"))
    srv = create_server(port=port)
    print(f"separate_worker listening on :{port}", flush=True)
    srv.serve_forever()
