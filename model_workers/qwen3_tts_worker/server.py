"""Entry point for the Qwen3-TTS worker.

Run with WORKER_MODEL_MODE=mock for a CPU-only pipeline check, or with the
pinned checkpoint mounted for real inference.
"""

from __future__ import annotations

import logging
import sys
import time

from common import metrics
from common.config import load_config
from common.errors import ModelUnavailable
from common.logging import configure
from common.mock_backend import MockBackend
from common.server import serve

MODEL_VERSION = "Qwen3-TTS-12Hz-0.6B-Base"


def main() -> int:
    cfg = load_config("qwen3tts", MODEL_VERSION)
    configure(cfg.log_level)
    log = logging.getLogger("qwen3tts")
    if cfg.mock:
        log.warning("worker started in mock mode: no GPU model is loaded")
        backend = MockBackend(cfg)
    else:
        from qwen3_tts_worker.backend import Qwen3TTSBackend

        backend = Qwen3TTSBackend(cfg)
    started = time.time()
    try:
        backend.load()
    except ModelUnavailable as exc:
        log.error("model unavailable: %s", exc)
        return 1
    metrics.MODEL_LOAD_SECONDS.labels(engine=cfg.engine).set(time.time() - started)
    log.info("model loaded", extra={"extra_fields": {
        "model_version": cfg.model_version, "load_seconds": round(time.time() - started, 2),
    }})
    serve(cfg, backend)
    return 0


if __name__ == "__main__":
    sys.exit(main())
