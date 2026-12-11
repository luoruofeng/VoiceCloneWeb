"""Prometheus metrics for model workers.

Cardinality is bounded: labels are engine and result only. Task ids belong in
logs, never in metric labels.
"""

from __future__ import annotations

from prometheus_client import Counter, Gauge, Histogram, start_http_server

INFERENCE_TOTAL = Counter(
    "worker_inference_total", "Inference requests by engine and result", ["engine", "result"]
)
INFERENCE_SECONDS = Histogram(
    "worker_inference_seconds", "Inference wall time", ["engine"],
    buckets=(0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300),
)
RTF = Histogram(
    "worker_rtf", "Real time factor (inference wall time / audio seconds)", ["engine"],
    buckets=(0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10),
)
INFLIGHT = Gauge("worker_inflight", "In flight inference calls", ["engine"])
QUEUE_DEPTH = Gauge("worker_queue_depth", "Waiting calls", ["engine"])
MODEL_LOAD_SECONDS = Gauge("worker_model_load_seconds", "Model load time", ["engine"])
GPU_MEMORY_MB = Gauge("worker_gpu_memory_used_mb", "GPU memory in use", ["engine", "device"])
GPU_UTIL = Gauge("worker_gpu_utilization", "GPU utilization ratio", ["engine", "device"])
OOM_TOTAL = Counter("worker_oom_total", "CUDA out of memory events", ["engine"])
INVALID_OUTPUT_TOTAL = Counter("worker_invalid_output_total", "Invalid output detection", ["engine"])
CANCELLED_TOTAL = Counter("worker_cancelled_total", "Cancelled requests", ["engine"])


def serve(port: int) -> None:
    if port > 0:
        start_http_server(port)


def observe_gpu(engine: str, device: str = "cuda:0") -> None:
    """Best effort GPU gauges; never fail a request because telemetry broke."""
    try:
        import torch

        if not torch.cuda.is_available():
            return
        index = 0
        if ":" in device:
            index = int(device.split(":", 1)[1])
        used = torch.cuda.memory_allocated(index) / (1024 * 1024)
        GPU_MEMORY_MB.labels(engine=engine, device=device).set(used)
        utilisation = torch.cuda.utilization(index) if hasattr(torch.cuda, "utilization") else 0
        GPU_UTIL.labels(engine=engine, device=device).set(float(utilisation) / 100.0)
    except Exception:  # noqa: BLE001 - telemetry must never break inference
        return
