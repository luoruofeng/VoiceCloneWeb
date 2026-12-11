"""Audio encoding, watermark and output validation tests (no GPU required)."""

from __future__ import annotations

import os
import tempfile
import unittest

from tests.support import make_config  # noqa: F401 - ensures sys.path setup

from common.audio import (
    OutputInvalid,
    Silence,
    encode_wav_pcm16,
    inspect,
    sine,
    wav_bytes_to_float,
    write_wav,
)


class AudioTest(unittest.TestCase):
    def test_sine_roundtrip(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "out.wav")
            write_wav(path, sine(24000, 1.0), 24000, "AI-generated synthetic speech")
            info = inspect(path, max_seconds=5)
            self.assertEqual(info.sample_rate, 24000)
            self.assertEqual(info.channels, 1)
            self.assertAlmostEqual(info.duration_ms, 1000, delta=5)
            self.assertGreater(info.peak, 0.01)
            self.assertGreater(info.rms, 0.001)

    def test_watermark_is_embedded(self):
        payload = encode_wav_pcm16(sine(16000, 0.2), 16000, "AI-generated synthetic speech")
        self.assertTrue(payload.startswith(b"RIFF"))
        self.assertIn(b"ICMT", payload)
        self.assertIn(b"AI-generated synthetic speech", payload)

    def test_no_watermark_when_empty(self):
        payload = encode_wav_pcm16(sine(16000, 0.2), 16000, "")
        self.assertNotIn(b"ICMT", payload)

    def test_silence_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "silent.wav")
            write_wav(path, [0.0] * 24000, 24000, "marker")
            with self.assertRaises(OutputInvalid):
                inspect(path, max_seconds=5)

    def test_too_long_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "long.wav")
            write_wav(path, sine(8000, 2.0), 8000, "marker")
            with self.assertRaises(OutputInvalid):
                inspect(path, max_seconds=1)

    def test_not_a_wav_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "junk.wav")
            with open(path, "wb") as handle:
                handle.write(b"not a wav file")
            with self.assertRaises(OutputInvalid):
                inspect(path, max_seconds=5)

    def test_pcm_clipping_is_clamped(self):
        payload = encode_wav_pcm16([2.0, -2.0, 0.0], 8000, "")
        # 12 data bytes expected for three 16-bit samples.
        self.assertIn(b"data", payload)
        samples = wav_bytes_to_float(payload[payload.index(b"data") + 8:])
        self.assertEqual(samples[0], 32767 / 32768.0)
        self.assertLess(samples[1], -0.99)

    def test_silence_ratio_helper(self):
        self.assertEqual(Silence.ratio([]), 1.0)
        self.assertAlmostEqual(Silence.ratio([0.0, 0.5, 0.0, 0.5]), 0.5)


if __name__ == "__main__":
    unittest.main()
