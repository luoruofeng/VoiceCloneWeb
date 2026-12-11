"""Container health probe.

Calls the worker's own Health RPC instead of checking a TCP port, so a process
that is alive but has not finished loading its model is not reported healthy.
"""

from __future__ import annotations

import os
import sys

import grpc

from . import proto

inference_pb2 = proto.inference_pb2


def main() -> int:
    addr = os.environ.get("WORKER_HEALTHCHECK_ADDR", "127.0.0.1:50051")
    timeout = float(os.environ.get("WORKER_HEALTHCHECK_TIMEOUT", "3"))
    use_tls = os.environ.get("WORKER_HEALTHCHECK_TLS", "").lower() in {"1", "true", "yes"}
    try:
        if use_tls:
            ca_path = os.environ.get("WORKER_TLS_CA", "")
            ca = b""
            if ca_path:
                with open(ca_path, "rb") as handle:
                    ca = handle.read()
            credentials = grpc.ssl_channel_credentials(root_certificates=ca or None)
            channel = grpc.secure_channel(addr, credentials)
        else:
            channel = grpc.insecure_channel(addr)
        with channel:
            stub = proto.inference_pb2_grpc.InferenceStub(channel)
            response = stub.Health(inference_pb2.HealthRequest(), timeout=timeout)
    except Exception as exc:  # noqa: BLE001 - any failure means unhealthy
        print(f"health check failed: {exc}", file=sys.stderr)
        return 1
    if not response.ready:
        print("worker is not ready", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
