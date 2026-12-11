"""Worker configuration.

Every value that affects model output is pinned: checkpoint, revision, dtype and
runtime versions come from the environment but are validated against the model
version the Go control plane expects. A worker that serves a different
checkpoint must fail readiness instead of silently producing a different voice.
"""

from __future__ import annotations

import os
from dataclasses import dataclass, field


def _env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def _env_int(name: str, default: int) -> int:
    raw = _env(name)
    if not raw:
        return default
    return int(raw)


def _env_float(name: str, default: float) -> float:
    raw = _env(name)
    if not raw:
        return default
    return float(raw)


def _env_bool(name: str, default: bool) -> bool:
    raw = _env(name).lower()
    if not raw:
        return default
    return raw in {"1", "true", "yes", "on"}


@dataclass(frozen=True)
class WorkerConfig:
    # Identity
    engine: str
    model_version: str
    # Networking
    listen_addr: str
    metrics_port: int
    # Model runtime
    model_mode: str  # real | mock
    model_path: str
    device: str
    dtype: str
    max_concurrency: int
    max_text_chars: int
    max_output_seconds: int
    # TLS (mTLS between control plane and worker)
    tls_cert: str = ""
    tls_key: str = ""
    tls_ca: str = ""
    # Watermark / AI labelling
    watermark_text: str = "AI-generated synthetic speech"
    log_level: str = "info"
    weights_sha256: str = ""
    extra: dict = field(default_factory=dict)

    @property
    def use_tls(self) -> bool:
        return bool(self.tls_cert and self.tls_key)

    @property
    def mock(self) -> bool:
        return self.model_mode == "mock"

    def validate(self) -> None:
        if not self.engine:
            raise ValueError("WORKER_ENGINE is required")
        if not self.model_version:
            raise ValueError("WORKER_MODEL_VERSION is required")
        if self.max_concurrency <= 0:
            raise ValueError("WORKER_MAX_CONCURRENCY must be positive")
        if self.model_mode not in {"real", "mock"}:
            raise ValueError("WORKER_MODEL_MODE must be 'real' or 'mock'")
        if self.model_mode == "real" and not self.model_path:
            raise ValueError("WORKER_MODEL_PATH is required in real mode")

        if self.max_output_seconds <= 0:
            raise ValueError("WORKER_MAX_OUTPUT_SECONDS must be positive")


def load_config(engine: str, model_version: str) -> WorkerConfig:
    cfg = WorkerConfig(
        engine=engine,
        model_version=_env("WORKER_MODEL_VERSION", model_version),
        listen_addr=_env("WORKER_LISTEN_ADDR", "0.0.0.0:50051"),
        metrics_port=_env_int("WORKER_METRICS_PORT", 9100),
        model_mode=_env("WORKER_MODEL_MODE", "real"),
        model_path=_env("WORKER_MODEL_PATH", ""),
        device=_env("WORKER_DEVICE", "cuda:0"),
        dtype=_env("WORKER_DTYPE", "bfloat16"),
        max_concurrency=_env_int("WORKER_MAX_CONCURRENCY", 1),
        max_text_chars=_env_int("WORKER_MAX_TEXT_CHARS", 2000),
        max_output_seconds=_env_int("WORKER_MAX_OUTPUT_SECONDS", 600),
        tls_cert=_env("WORKER_TLS_CERT", ""),
        tls_key=_env("WORKER_TLS_KEY", ""),
        tls_ca=_env("WORKER_TLS_CA", ""),
        watermark_text=_env("WORKER_WATERMARK_TEXT", "AI-generated synthetic speech"),
        log_level=_env("WORKER_LOG_LEVEL", "info"),
        weights_sha256=_env("WORKER_WEIGHTS_SHA256", ""),
        extra={
            "fp16": _env_bool("WORKER_FP16", False),
            "vocoder_path": _env("WORKER_VOCODER_PATH", ""),
            "model_revision": _env("WORKER_MODEL_REVISION", ""),
            "temperature": _env_float("WORKER_TEMPERATURE", 0.0),
        },
    )
    cfg.validate()
    return cfg
