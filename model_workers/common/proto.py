"""Import the generated gRPC stubs.

The .proto file is the shared contract with the Go control plane. Generated code
is committed so images do not need protoc at build time.
"""

from __future__ import annotations

import pathlib
import sys

_GEN = pathlib.Path(__file__).resolve().parent / "gen"
if str(_GEN) not in sys.path:
    sys.path.insert(0, str(_GEN))

from inference.v1 import inference_pb2, inference_pb2_grpc  # noqa: E402

__all__ = ["inference_pb2", "inference_pb2_grpc"]
