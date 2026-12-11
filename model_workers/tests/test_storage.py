"""Shared filesystem storage tests.

The worker and the API share one data directory, so every path the worker
touches is absolute and every write is atomic.
"""

from __future__ import annotations

import os
import shutil
import tempfile
import unittest

from common.storage import ObjectStore, ObjectStoreError


class ObjectStoreTest(unittest.TestCase):
    def setUp(self):
        self.store = ObjectStore()
        self.dir = tempfile.mkdtemp(prefix="vc-store-")

    def tearDown(self):
        shutil.rmtree(self.dir, ignore_errors=True)

    def _reference(self, payload: bytes = b"RIFFreference") -> str:
        path = os.path.join(self.dir, "reference.wav")
        with open(path, "wb") as handle:
            handle.write(payload)
        return path

    def test_fetch_copies_reference_and_keeps_master(self):
        source = self._reference()
        copy = self.store.fetch(source)
        try:
            self.assertNotEqual(copy, source)
            with open(copy, "rb") as handle:
                self.assertEqual(handle.read(), b"RIFFreference")
            # The master must survive: every later synthesis reads it again.
            self.assertTrue(os.path.exists(source))
        finally:
            os.remove(copy)

    def test_fetch_rejects_relative_path(self):
        with self.assertRaises(ObjectStoreError):
            self.store.fetch("voices/voice-1/reference.wav")

    def test_fetch_rejects_missing_file(self):
        with self.assertRaises(ObjectStoreError):
            self.store.fetch(os.path.join(self.dir, "absent.wav"))

    def test_fetch_verifies_checksum(self):
        source = self._reference()
        with self.assertRaises(ObjectStoreError):
            self.store.fetch(source, "0" * 64)

    def test_upload_bytes_writes_the_final_path_only(self):
        target = os.path.join(self.dir, "out", "job", "0.wav")
        self.store.upload_bytes(b"RIFFoutput", target, "audio/wav")
        with open(target, "rb") as handle:
            self.assertEqual(handle.read(), b"RIFFoutput")
        self.assertFalse(os.path.exists(target + ".part"))

    def test_upload_bytes_rejects_relative_path(self):
        with self.assertRaises(ObjectStoreError):
            self.store.upload_bytes(b"x", "out/job/0.wav", "audio/wav")


if __name__ == "__main__":
    unittest.main()
