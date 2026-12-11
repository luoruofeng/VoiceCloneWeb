"""Weight integrity verification.

A worker must not serve a checkpoint that differs from the one the control
plane pinned. Operators record the digest of the mounted weight directory in
``WORKER_WEIGHTS_SHA256``; when set, the worker hashes every file (sorted, with
relative paths) before loading the model and refuses to start on mismatch.
"""

from __future__ import annotations

import hashlib
import os

from .errors import ModelUnavailable


def directory_digest(path: str) -> str:
    if not os.path.isdir(path):
        raise ModelUnavailable(f"model path is not a directory: {path}")
    digest = hashlib.sha256()
    entries = []
    for root, dirs, files in os.walk(path):
        dirs.sort()
        for name in sorted(files):
            full = os.path.join(root, name)
            entries.append((os.path.relpath(full, path), full))
    if not entries:
        raise ModelUnavailable(f"model path is empty: {path}")
    for relative, full in entries:
        digest.update(relative.encode("utf-8"))
        digest.update(b"\0")
        with open(full, "rb") as handle:
            for chunk in iter(lambda: handle.read(1 << 20), b""):
                digest.update(chunk)
    return digest.hexdigest()


def verify_weights(path: str, expected: str) -> None:
    """Verify the directory digest when an expected value is configured."""
    if not expected:
        return
    actual = directory_digest(path)
    if actual.lower() != expected.strip().lower():
        raise ModelUnavailable(
            f"weight digest mismatch for {path}: expected {expected}, got {actual}"
        )


__all__ = ["directory_digest", "verify_weights"]
