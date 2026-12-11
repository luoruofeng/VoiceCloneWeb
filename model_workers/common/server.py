"""gRPC server for the model worker.

The servicer owns the request lifecycle: validate, fetch the reference, run the
backend, validate the output and write it at the path the control plane chose.
Backends only know how to turn text into samples.
"""

from __future__ import annotations

import logging
import os
import signal
import threading
import time
from concurrent import futures

import grpc

from . import metrics, proto
from .audio import OutputInvalid, inspect, make_temp_path, read_bytes, write_wav
from .errors import Cancelled
from .config import WorkerConfig
from .logging import bound_context, parse_traceparent
from .storage import ObjectStore, ObjectStoreError

inference_pb2 = proto.inference_pb2
inference_pb2_grpc = proto.inference_pb2_grpc

log = logging.getLogger("worker")


class InferenceService(inference_pb2_grpc.InferenceServicer):
    def __init__(self, cfg: WorkerConfig, backend, store: ObjectStore | None = None):
        self.cfg = cfg
        self.backend = backend
        self.store = store or ObjectStore()
        self._ready = False
        self._lock = threading.Lock()
        self._inflight = 0

    def mark_ready(self) -> None:
        with self._lock:
            self._ready = True

    # -- RPCs -------------------------------------------------------------

    def Synthesize(self, request, context):  # noqa: N802 - gRPC method name
        trace, request_id = parse_traceparent(context.invocation_metadata())
        with bound_context(trace, request_id, request.voice_id, self.cfg.engine):
            text = (request.text or "").strip()
            if not text:
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, "text must not be empty")
            if len(text) > self.cfg.max_text_chars:
                context.abort(
                    grpc.StatusCode.INVALID_ARGUMENT,
                    f"text exceeds {self.cfg.max_text_chars} characters",
                )
            output_path = request.output_path
            if not output_path:
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, "output_path is required")
            if not request.reference.path:
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, "reference audio is required")
            max_seconds = min(
                self.cfg.max_output_seconds,
                request.max_output_seconds or self.cfg.max_output_seconds,
            )

            with self._lock:
                self._inflight += 1
            metrics.INFLIGHT.labels(engine=self.cfg.engine).inc()

            ref_path, out_path = "", ""
            started = time.time()
            try:
                ref_path = self.store.fetch(
                    request.reference.path,
                    request.reference.sha256,
                )

                samples, sample_rate = self.backend.synthesize(
                    text,
                    voice_id=request.voice_id,
                    reference_sha256=request.reference.sha256,
                    reference_path=ref_path,
                    transcript=request.transcript,
                    language=request.language,
                    should_cancel=lambda: not context.is_active(),
                )
                inference_seconds = time.time() - started

                out_path = make_temp_path()
                write_wav(out_path, samples, sample_rate, self.cfg.watermark_text)
                info = inspect(out_path, max_seconds)
                payload = read_bytes(out_path)
                self.store.upload_bytes(payload, output_path, "audio/wav")

                audio_seconds = max(info.duration_ms / 1000.0, 0.001)
                metrics.INFERENCE_TOTAL.labels(engine=self.cfg.engine, result="success").inc()
                metrics.INFERENCE_SECONDS.labels(engine=self.cfg.engine).observe(inference_seconds)
                metrics.RTF.labels(engine=self.cfg.engine).observe(inference_seconds / audio_seconds)
                metrics.observe_gpu(self.cfg.engine, self.cfg.device)

                return inference_pb2.SynthesizeResponse(
                    output_path=output_path,
                    duration_ms=info.duration_ms,
                    sample_rate=info.sample_rate,
                    format="wav",
                )
            except Cancelled:
                metrics.CANCELLED_TOTAL.labels(engine=self.cfg.engine).inc()
                context.abort(grpc.StatusCode.CANCELLED, "request cancelled")
            except OutputInvalid as exc:
                metrics.INVALID_OUTPUT_TOTAL.labels(engine=self.cfg.engine).inc()
                context.abort(grpc.StatusCode.FAILED_PRECONDITION, f"invalid output: {exc}")
            except ObjectStoreError as exc:
                metrics.INFERENCE_TOTAL.labels(engine=self.cfg.engine, result="storage_error").inc()
                context.abort(grpc.StatusCode.UNAVAILABLE, f"object storage: {exc}")
            except ValueError as exc:
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, str(exc))
            except Exception as exc:  # noqa: BLE001
                if "out of memory" in str(exc).lower():
                    metrics.OOM_TOTAL.labels(engine=self.cfg.engine).inc()
                    context.abort(grpc.StatusCode.RESOURCE_EXHAUSTED, "CUDA out of memory")
                log.exception("synthesis failed")
                metrics.INFERENCE_TOTAL.labels(engine=self.cfg.engine, result="error").inc()
                context.abort(grpc.StatusCode.INTERNAL, f"synthesis failed: {exc}")
            finally:
                with self._lock:
                    self._inflight -= 1
                metrics.INFLIGHT.labels(engine=self.cfg.engine).dec()
                _safe_remove(ref_path)
                _safe_remove(out_path)

    def Health(self, request, context):  # noqa: N802 - gRPC method name
        with self._lock:
            ready = self._ready
            inflight = self._inflight
        gpu_mb = 0.0
        try:
            import torch

            if torch.cuda.is_available():
                gpu_mb = torch.cuda.memory_allocated(0) / (1024 * 1024)
        except Exception:  # noqa: BLE001 - optional telemetry
            gpu_mb = 0.0
        return inference_pb2.HealthResponse(
            ready=ready,
            model_version=self.cfg.model_version,
            inflight=inflight,
        )


def serve(cfg: WorkerConfig, backend, service: InferenceService | None = None) -> None:
    metrics.serve(cfg.metrics_port)
    service = service or InferenceService(cfg, backend)

    server = grpc.server(
        futures.ThreadPoolExecutor(max_workers=cfg.max_concurrency + 2),
        options=[
            ("grpc.max_receive_message_length", 4 * 1024 * 1024),
            ("grpc.max_send_message_length", 4 * 1024 * 1024),
            ("grpc.keepalive_time_ms", 30000),
            ("grpc.keepalive_timeout_ms", 10000),
        ],
    )
    inference_pb2_grpc.add_InferenceServicer_to_server(service, server)

    if cfg.use_tls:
        with open(cfg.tls_key, "rb") as handle:
            key = handle.read()
        with open(cfg.tls_cert, "rb") as handle:
            cert = handle.read()
        ca = b""
        if cfg.tls_ca:
            with open(cfg.tls_ca, "rb") as handle:
                ca = handle.read()
        credentials = grpc.ssl_server_credentials(
            ((key, cert),), root_certificates=ca or None, require_client_auth=bool(ca)
        )
        port = server.add_secure_port(cfg.listen_addr, credentials)
    else:
        port = server.add_insecure_port(cfg.listen_addr)
    if port == 0:
        raise RuntimeError(f"could not bind {cfg.listen_addr}")

    server.start()
    service.mark_ready()
    log.info(
        "worker listening",
        extra={"extra_fields": {
            "addr": cfg.listen_addr,
            "engine": cfg.engine,
            "model_version": cfg.model_version,
            "tls": cfg.use_tls,
            "max_concurrency": cfg.max_concurrency,
        }},
    )

    stop = threading.Event()

    def _handle_signal(signum, _frame):
        log.info("shutdown signal received", extra={"extra_fields": {"signal": signum}})
        stop.set()

    signal.signal(signal.SIGTERM, _handle_signal)
    signal.signal(signal.SIGINT, _handle_signal)
    stop.wait()
    server.stop(grace=30).wait()
    log.info("worker stopped")


def _safe_remove(path: str) -> None:
    if not path:
        return
    try:
        os.remove(path)
    except OSError:
        return


__all__ = ["InferenceService", "serve"]
