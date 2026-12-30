"""Audio stem separation worker (vocals / ambient BGM) with mock & Demucs support."""

from __future__ import annotations

import os
import shutil
import subprocess
from dataclasses import dataclass


@dataclass
class SeparateResult:
    vocals_path: str
    ambient_path: str


class MockSeparateBackend:
    """Fast CPU mock that copies input to vocals/ambient for local testing."""

    model_version = "mock-separate-v1"

    def separate(self, input_path: str, out_dir: str) -> SeparateResult:
        if not os.path.exists(input_path):
            raise FileNotFoundError(f"input audio not found: {input_path}")
        os.makedirs(out_dir, exist_ok=True)
        vocals = os.path.join(out_dir, "vocals.opus")
        ambient = os.path.join(out_dir, "ambient.opus")
        shutil.copyfile(input_path, vocals)
        shutil.copyfile(input_path, ambient)
        return SeparateResult(vocals_path=vocals, ambient_path=ambient)


class DemucsSeparateBackend:
    """Production stem separation using Demucs / MDX-Net."""

    model_version = "htdemucs"

    def separate(self, input_path: str, out_dir: str) -> SeparateResult:
        os.makedirs(out_dir, exist_ok=True)
        subprocess.run(
            ["python3", "-m", "demucs", "--two-stems=vocals", "-o", out_dir, input_path],
            check=True,
        )
        vocals = os.path.join(out_dir, "vocals.opus")
        ambient = os.path.join(out_dir, "ambient.opus")
        return SeparateResult(vocals_path=vocals, ambient_path=ambient)


def build_backend():
    mode = os.environ.get("VC_SEPARATE_MODE", "mock").lower()
    if mode == "mock":
        return MockSeparateBackend()
    return DemucsSeparateBackend()
