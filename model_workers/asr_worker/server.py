"""Lightweight HTTP/JSON bridge for asr_worker (shares volume with Go API)."""

from __future__ import annotations

import json
import os
from dataclasses import asdict
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from model_workers.asr_worker.backend import build_backend


def create_server(host: str = "0.0.0.0", port: int = 50052):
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
            if self.path != "/transcribe":
                self._send(404, {"error": "not found"})
                return
            length = int(self.headers.get("Content-Length", "0"))
            body = json.loads(self.rfile.read(length) or b"{}")
            try:
                res = backend.transcribe(body["audio_path"], body.get("language_hint", "auto"))
                self._send(
                    200,
                    {
                        "detected_language": res.detected_language,
                        "words": [asdict(w) for w in res.words],
                    },
                )
            except Exception as exc:
                self._send(500, {"error": str(exc)})

    return ThreadingHTTPServer((host, port), Handler)


if __name__ == "__main__":
    port = int(os.environ.get("VC_ASR_PORT", "50052"))
    srv = create_server(port=port)
    print(f"asr_worker listening on :{port}", flush=True)
    srv.serve_forever()
