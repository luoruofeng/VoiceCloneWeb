"""Shared fixtures for worker tests."""

from __future__ import annotations

import os
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from common.config import WorkerConfig  # noqa: E402


def make_config(**overrides) -> WorkerConfig:
    values = {
        "engine": "qwen3tts",
        "model_version": "Qwen3-TTS-12Hz-0.6B-Base",
        "listen_addr": "127.0.0.1:0",
        "metrics_port": 0,
        "model_mode": "mock",
        "model_path": "",
        "device": "cpu",
        "dtype": "float32",
        "max_concurrency": 2,
        "max_text_chars": 50,
        "max_output_seconds": 5,
    }
    values.update(overrides)
    return WorkerConfig(**values)


class FakeStore:
    """In-memory replacement for ObjectStore used by InferenceService tests."""

    def __init__(self, reference: bytes = b"RIFF0000WAVEfake-reference"):
        self.reference = reference
        self.uploads: dict[str, bytes] = {}
        self.content_types: dict[str, str] = {}
        self.fetched: list[str] = []

    def fetch(self, object_key: str, sha256: str = "") -> str:
        import tempfile

        fd, path = tempfile.mkstemp(prefix="vc-test-ref-", suffix=".bin")
        with os.fdopen(fd, "wb") as handle:
            handle.write(self.reference)
        self.fetched.append(object_key)
        return path

    def upload_bytes(self, data: bytes, object_key: str, content_type: str) -> str:
        self.uploads[object_key] = data
        self.content_types[object_key] = content_type
        return object_key


def start_service(service):
    """Start an in-process gRPC server and return (server, channel, stub)."""

    from concurrent import futures

    import grpc

    from common import proto

    server = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    proto.inference_pb2_grpc.add_InferenceServicer_to_server(service, server)
    port = server.add_insecure_port("127.0.0.1:0")
    server.start()
    channel = grpc.insecure_channel(f"127.0.0.1:{port}")
    stub = proto.inference_pb2_grpc.InferenceStub(channel)
    return server, channel, stub


def synth_request(pb2, **overrides):
    values = {
        "voice_id": "voice-1",
        "reference": pb2.AudioRef(path="tenants/t/voices/v/sample.wav"),
        "transcript": "reference transcript",
        "text": "hello world",
        "output_path": "tenants/t/tasks/task-1/out.wav",
        "format": "wav",
        "sample_rate": 24000,
        "max_output_seconds": 5,
        "language": "zh",
    }
    values.update(overrides)
    return pb2.SynthesizeRequest(**values)
