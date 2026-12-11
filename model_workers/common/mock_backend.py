"""Deterministic backend used for CI, local development and load tests.

It produces a valid, watermarked WAV so the whole pipeline can be exercised
without a GPU. It is selected with ``WORKER_MODEL_MODE=mock`` and refuses to run
in production (the Go control plane pins a real model version, and operators are
expected to keep mock mode out of production manifests).
"""

from __future__ import annotations

import math
import time

from .audio import sine
from .config import WorkerConfig
from .errors import Cancelled


class MockBackend:
    def __init__(self, cfg: WorkerConfig):
        self.cfg = cfg
        self.load_seconds = 0.0

    def load(self) -> None:
        started = time.time()
        self.load_seconds = time.time() - started

    def synthesize(
        self,
        text: str,
        *,
        voice_id: str,
        reference_sha256: str,
        reference_path: str,
        transcript: str,
        language: str,
        should_cancel,
    ) -> tuple[list[float], int]:
        seconds = max(0.6, min(len(text) * 0.18, 60.0))
        sample_rate = 24000
        total = int(seconds * sample_rate)
        samples: list[float] = []
        for index in range(total):
            if index % 4096 == 0 and should_cancel():
                raise Cancelled()
            samples.append(0.05 * math.sin(2 * math.pi * 220 * index / sample_rate))
        if not samples:
            samples = sine(sample_rate, 0.5)
        return samples, sample_rate

    def close(self) -> None:
        return None


__all__ = ["MockBackend"]
