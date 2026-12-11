"""Worker configuration validation tests."""

from __future__ import annotations

import os
import unittest
from unittest import mock

from tests.support import make_config

from common.config import load_config


class ConfigTest(unittest.TestCase):
    def test_valid_mock_config(self):
        cfg = make_config()
        cfg.validate()
        self.assertTrue(cfg.mock)
        self.assertFalse(cfg.use_tls)

    def test_concurrency_must_be_positive(self):
        cfg = make_config(max_concurrency=0)
        with self.assertRaises(ValueError):
            cfg.validate()

    def test_real_mode_requires_model_path(self):
        cfg = make_config(model_mode="real", model_path="")
        with self.assertRaises(ValueError):
            cfg.validate()

    def test_unknown_mode_is_rejected(self):
        cfg = make_config(model_mode="turbo")
        with self.assertRaises(ValueError):
            cfg.validate()

    def test_load_config_from_environment(self):
        env = {
            "WORKER_MODEL_MODE": "mock",
            "WORKER_MAX_CONCURRENCY": "3",
            "WORKER_MAX_TEXT_CHARS": "120",
            "WORKER_TLS_CERT": "cert.pem",
            "WORKER_TLS_KEY": "key.pem",
        }
        with mock.patch.dict(os.environ, env, clear=True):
            cfg = load_config("qwen3tts", "Qwen3-TTS-12Hz-0.6B-Base")
        self.assertEqual(cfg.max_concurrency, 3)
        self.assertEqual(cfg.max_text_chars, 120)
        self.assertTrue(cfg.use_tls)

    def test_wrong_model_version_override_is_respected(self):
        env = {
            "WORKER_MODEL_MODE": "mock",
            "WORKER_MODEL_VERSION": "some-other-checkpoint",
        }
        with mock.patch.dict(os.environ, env, clear=True):
            cfg = load_config("qwen3tts", "Qwen3-TTS-12Hz-0.6B-Base")
        self.assertEqual(cfg.model_version, "some-other-checkpoint")


if __name__ == "__main__":
    unittest.main()
