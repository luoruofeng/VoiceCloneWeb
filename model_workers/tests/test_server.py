"""gRPC servicer tests using the deterministic mock backend.

These cover the contract the Go control plane relies on: input limits, output
validation and the shape of the result.
"""

from __future__ import annotations

import unittest

import grpc

from tests.support import FakeStore, make_config, start_service, synth_request

from common import proto
from common.mock_backend import MockBackend
from common.server import InferenceService

pb2 = proto.inference_pb2


class ServerTest(unittest.TestCase):
    def setUp(self):
        self.cfg = make_config()
        self.store = FakeStore()
        self.backend = MockBackend(self.cfg)
        self.backend.load()
        self.service = InferenceService(self.cfg, self.backend, store=self.store)
        self.server, self.channel, self.stub = start_service(self.service)

    def tearDown(self):
        self.channel.close()
        self.server.stop(0)

    def test_health_reports_readiness(self):
        response = self.stub.Health(pb2.HealthRequest(), timeout=2)
        self.assertFalse(response.ready)
        self.assertEqual(response.model_version, self.cfg.model_version)
        self.service.mark_ready()
        response = self.stub.Health(pb2.HealthRequest(), timeout=2)
        self.assertTrue(response.ready)

    def test_synthesize_writes_watermarked_output(self):
        response = self.stub.Synthesize(synth_request(pb2), timeout=10)
        self.assertEqual(response.output_path, "tenants/t/tasks/task-1/out.wav")
        self.assertEqual(response.format, "wav")
        self.assertEqual(response.sample_rate, 24000)
        self.assertGreater(response.duration_ms, 0)
        payload = self.store.uploads[response.output_path]
        self.assertTrue(payload.startswith(b"RIFF"))
        self.assertIn(b"ICMT", payload)
        self.assertEqual(self.store.content_types[response.output_path], "audio/wav")
        self.assertEqual(self.store.fetched, ["tenants/t/voices/v/sample.wav"])
        # The temporary reference file must be removed after the call.
        self.assertFalse(any(p.startswith("vc-test-ref-") for p in _tmp_files()))

    def test_empty_text_is_rejected(self):
        request = synth_request(pb2, text="   ")
        with self.assertRaises(grpc.RpcError) as ctx:
            self.stub.Synthesize(request, timeout=5)
        self.assertEqual(ctx.exception.code(), grpc.StatusCode.INVALID_ARGUMENT)

    def test_over_long_text_is_rejected(self):
        request = synth_request(pb2, text="x" * (self.cfg.max_text_chars + 1))
        with self.assertRaises(grpc.RpcError) as ctx:
            self.stub.Synthesize(request, timeout=5)
        self.assertEqual(ctx.exception.code(), grpc.StatusCode.INVALID_ARGUMENT)

    def test_missing_output_path_is_rejected(self):
        request = synth_request(pb2, output_path="")
        with self.assertRaises(grpc.RpcError) as ctx:
            self.stub.Synthesize(request, timeout=5)
        self.assertEqual(ctx.exception.code(), grpc.StatusCode.INVALID_ARGUMENT)

    def test_missing_reference_is_rejected(self):
        request = synth_request(pb2, reference=pb2.AudioRef())
        with self.assertRaises(grpc.RpcError) as ctx:
            self.stub.Synthesize(request, timeout=5)
        self.assertEqual(ctx.exception.code(), grpc.StatusCode.INVALID_ARGUMENT)


def _tmp_files():
    import glob
    import os
    import tempfile

    return [os.path.basename(p) for p in glob.glob(os.path.join(tempfile.gettempdir(), "vc-*"))]


if __name__ == "__main__":
    unittest.main()
