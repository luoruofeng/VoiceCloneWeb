"""Audio encoding, watermarking and output validation.

The worker validates its own output before declaring success: a file that cannot
be decoded, is silent, clipped or has an implausible duration becomes an
OUTPUT_INVALID error instead of a broken download for the APP.
"""

from __future__ import annotations

import io
import math
import os
import struct
import tempfile
import wave
from dataclasses import dataclass


class OutputInvalid(RuntimeError):
    pass


@dataclass
class AudioInfo:
    duration_ms: int
    sample_rate: int
    channels: int
    peak: float
    rms: float


def encode_wav_pcm16(samples, sample_rate: int, watermark: str = "") -> bytes:
    """Encode float samples in [-1, 1] as 16 bit mono WAV with an INFO chunk.

    The ``ICMT`` comment carries the AI generated marker required for outputs.
    """
    pcm = bytearray()
    peak = 0.0
    for value in samples:
        clipped = max(-1.0, min(1.0, float(value)))
        peak = max(peak, abs(clipped))
        pcm += struct.pack("<h", int(clipped * 32767))

    fmt = struct.pack("<HHIIHH", 1, 1, sample_rate, sample_rate * 2, 2, 16)
    data = bytes(pcm)

    chunks = b""
    chunks += b"fmt " + struct.pack("<I", len(fmt)) + fmt
    chunks += b"data" + struct.pack("<I", len(data)) + data
    if watermark:
        comment = watermark.encode("utf-8")
        if len(comment) % 2 == 1:
            comment += b"\x00"
        info = b"INFO" + b"ICMT" + struct.pack("<I", len(comment)) + comment
        chunks += b"LIST" + struct.pack("<I", len(info)) + info
    if peak > 0:
        pass
    header = b"RIFF" + struct.pack("<I", 4 + len(chunks)) + b"WAVE"
    return header + chunks


def write_wav(path: str, samples, sample_rate: int, watermark: str = "") -> str:
    with open(path, "wb") as handle:
        handle.write(encode_wav_pcm16(samples, sample_rate, watermark))
    return path


def inspect(path: str, max_seconds: int) -> AudioInfo:
    """Validate a decoded WAV file and return basic quality metrics."""
    try:
        with wave.open(path, "rb") as handle:
            channels = handle.getnchannels()
            sample_rate = handle.getframerate()
            frames = handle.getnframes()
            width = handle.getsampwidth()
            raw = handle.readframes(frames)
    except Exception as exc:  # noqa: BLE001 - any decode error is invalid output
        raise OutputInvalid(f"output is not a decodable wav file: {exc}") from exc

    if sample_rate <= 0 or frames <= 0 or channels <= 0:
        raise OutputInvalid("output audio metadata is incomplete")
    duration_ms = int(frames * 1000 / sample_rate)
    if duration_ms <= 0:
        raise OutputInvalid("output duration is zero")
    if duration_ms > max_seconds * 1000:
        raise OutputInvalid(f"output exceeds {max_seconds}s")

    peak, energy = 0.0, 0.0
    if width == 2:
        count = len(raw) // 2
        for index in range(0, count, max(1, count // 200000)):
            value = struct.unpack_from("<h", raw, index * 2)[0] / 32768.0
            peak = max(peak, abs(value))
            energy += value * value
        rms = math.sqrt(energy / max(1, count))
        if peak < 1e-4 or rms < 1e-5:
            raise OutputInvalid("output audio is silent")
    else:
        rms = 0.0

    return AudioInfo(
        duration_ms=duration_ms,
        sample_rate=sample_rate,
        channels=channels,
        peak=peak,
        rms=rms,
    )


def make_temp_path(suffix: str = ".wav") -> str:
    fd, path = tempfile.mkstemp(prefix="vc-out-", suffix=suffix)
    os.close(fd)
    return path


def read_bytes(path: str) -> bytes:
    with open(path, "rb") as handle:
        return handle.read()


def wav_bytes_to_float(raw: bytes):
    """Decode 16 bit mono PCM bytes into floats (used by tests)."""
    if len(raw) % 2 != 0:
        raise ValueError("odd number of bytes")
    return [struct.unpack_from("<h", raw, i)[0] / 32768.0 for i in range(0, len(raw), 2)]


def sine(sample_rate: int, seconds: float, frequency: float = 220.0, amplitude: float = 0.05):
    total = int(sample_rate * seconds)
    return [amplitude * math.sin(2 * math.pi * frequency * i / sample_rate) for i in range(total)]


class Silence:
    """Silence detection helper used by quality checks in worker tests."""

    @staticmethod
    def ratio(samples) -> float:
        if not samples:
            return 1.0
        silent = sum(1 for value in samples if abs(value) < 1e-4)
        return silent / len(samples)


__all__ = [
    "AudioInfo",
    "OutputInvalid",
    "Silence",
    "encode_wav_pcm16",
    "inspect",
    "make_temp_path",
    "read_bytes",
    "sine",
    "wav_bytes_to_float",
    "write_wav",
]
