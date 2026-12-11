"""Reference and result storage for model workers.

In the minimal single machine deployment the API and the worker share one data
directory (the same volume mounted into both), so audio moves as absolute paths
instead of blobs or presigned URLs. Workers never resolve object keys: they copy
the reference into a private temp file and write results atomically at the path
the control plane chose.
"""

from __future__ import annotations

import hashlib
import os
import shutil
import tempfile

_MAX_BYTES = 64 * 1024 * 1024


class ObjectStoreError(RuntimeError):
    """Raised when the shared data directory cannot satisfy a request."""


class ObjectStore:
    def fetch(self, object_key: str, sha256: str = "") -> str:
        """Copy the reference audio and return the private temp copy.

        The caller deletes the returned path, so the master sample is copied
        instead of used in place: deleting it would break every later synthesis
        of that voice.
        """
        if not object_key or not os.path.isabs(object_key):
            raise ObjectStoreError("reference must be an absolute path")
        source = object_key
        if not os.path.exists(source):
            raise ObjectStoreError(f"reference file not found: {source}")
        size = os.path.getsize(source)
        if size <= 0:
            raise ObjectStoreError("reference file is empty")
        if size > _MAX_BYTES:
            raise ObjectStoreError("reference file exceeds the size limit")
        if sha256 and _sha256_file(source).lower() != sha256.lower():
            raise ObjectStoreError("reference checksum mismatch")

        fd, dst = tempfile.mkstemp(prefix="vc-ref-", suffix=os.path.splitext(source)[1] or ".bin")
        os.close(fd)
        try:
            shutil.copyfile(source, dst)
        except Exception:
            _safe_remove(dst)
            raise
        return dst

    def upload_bytes(self, data: bytes, object_key: str, content_type: str) -> str:
        """Write a result file atomically so the API never serves a partial file."""
        if not object_key or not os.path.isabs(object_key):
            raise ObjectStoreError("output path must be absolute")
        directory = os.path.dirname(object_key)
        if directory:
            os.makedirs(directory, exist_ok=True)
        tmp = object_key + ".part"
        try:
            with open(tmp, "wb") as handle:
                handle.write(data)
            os.replace(tmp, object_key)
        except Exception:
            _safe_remove(tmp)
            raise
        return object_key


def _sha256_file(path: str) -> str:
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _safe_remove(path: str) -> None:
    if not path:
        return
    try:
        os.remove(path)
    except OSError:
        pass
