"""Reference audio cache tests.

The cache is keyed by voice id and sample hash so a job that renders many
sentences decodes the reference once, and an idle voice is evicted once the
capacity is reached. These tests run without torch or the checkpoint.
"""

from __future__ import annotations

import unittest
from unittest import mock

from tests.support import make_config

from qwen3_tts_worker.backend import Qwen3TTSBackend, ReferenceCache


class ReferenceCacheTest(unittest.TestCase):
    def test_evicts_the_least_recently_used_entry(self):
        cache = ReferenceCache(capacity=2)
        cache.put(("v1", "a"), 1)
        cache.put(("v2", "b"), 2)
        cache.get(("v1", "a"))  # v1 becomes the most recent entry
        cache.put(("v3", "c"), 3)

        self.assertIsNone(cache.get(("v2", "b")))
        self.assertEqual(cache.get(("v1", "a")), 1)
        self.assertEqual(cache.get(("v3", "c")), 3)
        self.assertEqual(len(cache), 2)

    def test_capacity_must_be_positive(self):
        with self.assertRaises(ValueError):
            ReferenceCache(capacity=0)


class BackendReferenceTest(unittest.TestCase):
    def test_reference_is_decoded_once_per_voice(self):
        backend = Qwen3TTSBackend(make_config())
        loads = []

        def fake_load(path):
            loads.append(path)
            return [0.0], 24000

        with mock.patch(
            "qwen3_tts_worker.backend._load_reference", side_effect=fake_load
        ):
            first = backend._reference("voice-1", "sha-a", "/data/ref.wav")
            # The worker hands every request a fresh temp copy of the same
            # sample; the cache must still hit.
            second = backend._reference("voice-1", "sha-a", "/tmp/vc-ref-2.wav")

        self.assertEqual(len(loads), 1)
        self.assertIs(first, second)

    def test_a_new_sample_invalidates_the_entry(self):
        backend = Qwen3TTSBackend(make_config())
        loads = []

        def fake_load(path):
            loads.append(path)
            return [0.0], 24000

        with mock.patch(
            "qwen3_tts_worker.backend._load_reference", side_effect=fake_load
        ):
            backend._reference("voice-1", "sha-a", "/data/a.wav")
            backend._reference("voice-1", "sha-b", "/data/b.wav")

        self.assertEqual(len(loads), 2)


class BackendSynthesisTest(unittest.TestCase):
    def _run(self, transcript):
        backend = Qwen3TTSBackend(make_config())
        captured = {}

        class FakeModel:
            def generate_voice_clone(self, **kwargs):
                captured.update(kwargs)
                return [[0.1, -0.1]], 24000

        backend.model = FakeModel()
        with mock.patch(
            "qwen3_tts_worker.backend._load_reference",
            return_value=([0.0], 24000),
        ):
            samples, rate = backend.synthesize(
                "你好。",
                voice_id="v1",
                reference_sha256="sha",
                reference_path="/data/ref.wav",
                transcript=transcript,
                language="zh",
                should_cancel=lambda: False,
            )
        self.assertEqual(rate, 24000)
        self.assertEqual(samples, [0.1, -0.1])
        return captured

    def test_empty_transcript_uses_speaker_embedding_mode(self):
        kwargs = self._run("")
        self.assertTrue(kwargs["x_vector_only_mode"])
        self.assertNotIn("ref_text", kwargs)

    def test_transcript_enables_icl_mode(self):
        kwargs = self._run("参考文本")
        self.assertEqual(kwargs["ref_text"], "参考文本")
        self.assertFalse(kwargs["x_vector_only_mode"])


if __name__ == "__main__":
    unittest.main()
