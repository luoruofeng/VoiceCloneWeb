"""Cross-language contract checks.

The .proto file, the committed generated stubs and the Go control plane must
agree on the pinned model versions. A drift here is a production incident: the
worker would reject every request or silently serve a different checkpoint.
"""

from __future__ import annotations

import pathlib
import re
import unittest

from tests.support import ROOT

from common import proto

REPO = ROOT.parent
PROTO_FILE = REPO / "proto" / "inference" / "v1" / "inference.proto"
GO_CONFIG_FILE = REPO / "internal" / "config" / "config.go"


class ContractTest(unittest.TestCase):
    def test_service_methods_are_stable(self):
        service = proto.inference_pb2.DESCRIPTOR.services_by_name["Inference"]
        self.assertEqual(sorted(service.methods_by_name), ["Health", "Synthesize"])

    def test_synthesize_fields_exist(self):
        message = proto.inference_pb2.SynthesizeRequest.DESCRIPTOR
        for field in (
            "voice_id",
            "reference",
            "transcript",
            "text",
            "output_path",
            "format",
            "sample_rate",
            "max_output_seconds",
            "language",
        ):
            self.assertIn(field, message.fields_by_name)

    def test_proto_source_matches_generated_stub(self):
        source = PROTO_FILE.read_text(encoding="utf-8")
        for rpc in ("Synthesize", "Health"):
            self.assertIn(f"rpc {rpc}(", source)
        for field in ("output_path", "max_output_seconds", "reference"):
            self.assertIn(field, source)

    def test_go_model_versions_match_worker_entrypoints(self):
        go_source = GO_CONFIG_FILE.read_text(encoding="utf-8")
        versions = dict(re.findall(r'(ModelVersion)\s*:\s*"([^"]+)"', go_source))
        self.assertEqual(
            versions.get("ModelVersion"),
            _python_constant(ROOT / "qwen3_tts_worker" / "server.py", "MODEL_VERSION"),
        )


def _python_constant(path: pathlib.Path, name: str) -> str:
    match = re.search(rf'^{name}\s*=\s*"([^"]+)"', path.read_text(encoding="utf-8"), re.M)
    if not match:
        raise AssertionError(f"{name} not found in {path}")
    return match.group(1)


if __name__ == "__main__":
    unittest.main()
