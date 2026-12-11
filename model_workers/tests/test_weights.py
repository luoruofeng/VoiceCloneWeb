"""Weight manifest verification tests."""

from __future__ import annotations

import os
import tempfile
import unittest

from tests.support import make_config  # noqa: F401 - sys.path setup

from common.errors import ModelUnavailable
from common.weights import directory_digest, verify_weights


class WeightsTest(unittest.TestCase):
    def _write(self, root: str, name: str, payload: bytes) -> None:
        path = os.path.join(root, name)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as handle:
            handle.write(payload)

    def test_digest_is_stable_and_path_sensitive(self):
        with tempfile.TemporaryDirectory() as a, tempfile.TemporaryDirectory() as b:
            for root in (a, b):
                self._write(root, "model.safetensors", b"weights")
                self._write(root, "config.json", b"{}")
            self.assertEqual(directory_digest(a), directory_digest(b))
            self._write(b, "extra.txt", b"different")
            self.assertNotEqual(directory_digest(a), directory_digest(b))

    def test_verify_accepts_matching_digest(self):
        with tempfile.TemporaryDirectory() as root:
            self._write(root, "model.safetensors", b"weights")
            digest = directory_digest(root)
            verify_weights(root, digest.upper())

    def test_verify_rejects_mismatch(self):
        with tempfile.TemporaryDirectory() as root:
            self._write(root, "model.safetensors", b"weights")
            with self.assertRaises(ModelUnavailable):
                verify_weights(root, "0" * 64)

    def test_empty_or_missing_path_fails(self):
        with tempfile.TemporaryDirectory() as root:
            with self.assertRaises(ModelUnavailable):
                directory_digest(root)
        with self.assertRaises(ModelUnavailable):
            directory_digest("/nonexistent/model/path")

    def test_expected_digest_can_be_empty(self):
        # No manifest configured means "do not verify", not "reject".
        verify_weights("/nonexistent", "")


if __name__ == "__main__":
    unittest.main()
