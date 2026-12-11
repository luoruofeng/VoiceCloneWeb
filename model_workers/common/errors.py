"""Shared worker errors.

Cancellation and invalid output are deliberate control flow, not crashes: they
map to specific gRPC codes so the Go control plane can decide between retrying,
refunding and reporting a permanent failure.
"""

from __future__ import annotations


class Cancelled(RuntimeError):
    """Raised by a backend when it observes the cancellation flag."""


class ModelUnavailable(RuntimeError):
    """Raised when the checkpoint cannot be loaded or is not ready."""


__all__ = ["Cancelled", "ModelUnavailable"]
