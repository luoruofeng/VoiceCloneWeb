"""Qwen3-TTS 0.6B Base backend.

Pinned checkpoint: Qwen3-TTS-12Hz-0.6B-Base (Base provides zero-shot cloning;
the CustomVoice variant does not).

The exact method names below track the official ``qwen-tts`` package. Because the
package is released together with the checkpoint, verify the signatures against
the installed version when upgrading; ``_call`` degrades gracefully by dropping
unsupported keyword arguments and logging which ones were ignored instead of
silently changing behaviour.
"""

from __future__ import annotations

import inspect
import logging
import time
from collections import OrderedDict

from common.config import WorkerConfig
from common.errors import Cancelled, ModelUnavailable
from common.weights import verify_weights

log = logging.getLogger("qwen3tts")

_LANGUAGES = {
    "zh": "Chinese",
    "en": "English",
    "ja": "Japanese",
    "ko": "Korean",
    "de": "German",
    "fr": "French",
    "ru": "Russian",
    "pt": "Portuguese",
    "es": "Spanish",
    "it": "Italian",
}


class ReferenceCache:
    """LRU cache of decoded reference audio.

    Every sentence of a job reuses the same reference sample. Decoding it once
    per voice keeps the GPU busy with synthesis instead of file IO, while the
    bounded capacity means an idle voice is eventually evicted.
    """

    def __init__(self, capacity: int = 8):
        if capacity <= 0:
            raise ValueError("capacity must be positive")
        self.capacity = capacity
        self._items: OrderedDict[tuple[str, str], object] = OrderedDict()
        self.hits = 0
        self.misses = 0

    def get(self, key: tuple[str, str]):
        if key in self._items:
            self._items.move_to_end(key)
            self.hits += 1
            return self._items[key]
        self.misses += 1
        return None

    def put(self, key: tuple[str, str], value) -> None:
        self._items[key] = value
        self._items.move_to_end(key)
        while len(self._items) > self.capacity:
            self._items.popitem(last=False)

    def __len__(self) -> int:
        return len(self._items)


class Qwen3TTSBackend:
    def __init__(self, cfg: WorkerConfig):
        self.cfg = cfg
        self.model = None
        self._refs = ReferenceCache(capacity=8)

    # -- lifecycle --------------------------------------------------------

    def load(self) -> None:
        verify_weights(self.cfg.model_path, self.cfg.weights_sha256)
        try:
            import torch
            from qwen_tts import Qwen3TTSModel
        except Exception as exc:  # noqa: BLE001
            raise ModelUnavailable(f"qwen-tts runtime is unavailable: {exc}") from exc

        dtype = getattr(torch, self.cfg.dtype, torch.bfloat16)
        try:
            self.model = Qwen3TTSModel.from_pretrained(
                self.cfg.model_path,
                device_map=self.cfg.device,
                dtype=dtype,
                revision=self.cfg.extra.get("model_revision") or None,
            )
        except Exception as exc:  # noqa: BLE001
            raise ModelUnavailable(f"failed to load {self.cfg.model_path}: {exc}") from exc

        # Warm up so the first production request does not pay kernel compilation
        # and allocator costs.
        try:
            self.model.generate_voice_clone(
                text="你好。",
                language="Chinese",
                ref_audio=self._silence_reference(torch),
                x_vector_only_mode=True,
            )
        except Exception as exc:  # noqa: BLE001 - warmup must not be fatal
            log.warning("warmup failed, continuing: %s", exc)

    def _silence_reference(self, torch):
        import soundfile  # noqa: F401  (ensure the codec is present)

        import numpy as np

        sample_rate = 24000
        samples = np.zeros(sample_rate * 3, dtype=np.float32)
        return (samples, sample_rate)

    # -- reference audio --------------------------------------------------

    def _reference(self, voice_id: str, reference_sha256: str, path: str):
        """Return the cached decoded reference, loading it on the first use."""
        key = (voice_id or path, reference_sha256 or path)
        cached = self._refs.get(key)
        if cached is not None:
            return cached
        samples, sample_rate = _load_reference(path)
        value = (samples, sample_rate)
        self._refs.put(key, value)
        return value

    # -- engine API -------------------------------------------------------

    def synthesize(
        self,
        text,
        *,
        voice_id,
        reference_sha256,
        reference_path,
        transcript,
        language,
        should_cancel,
    ):
        if self.model is None:
            raise ModelUnavailable("model is not loaded")
        if should_cancel():
            raise Cancelled()

        reference = self._reference(voice_id, reference_sha256, reference_path)
        kwargs = {
            "text": text,
            "language": _LANGUAGES.get((language or "zh").lower(), "Auto"),
            "ref_audio": reference,
        }
        if transcript:
            # The reference transcript sharpens the clone; the installed package
            # ignores it when the keyword is not supported.
            kwargs["ref_text"] = transcript
            kwargs["x_vector_only_mode"] = False
        else:
            # Without a reference transcript the package requires speaker
            # embedding-only mode (ICL mode refuses an empty ref_text).
            kwargs["x_vector_only_mode"] = True

        started = time.time()
        wavs, sample_rate = _call_supported(self.model.generate_voice_clone, kwargs)
        log.debug("generated %s samples in %.2fs", len(wavs), time.time() - started)
        if should_cancel():
            raise Cancelled()

        waveform = wavs[0] if isinstance(wavs, (list, tuple)) else wavs
        samples = _to_float_list(waveform)
        if not samples:
            raise ValueError("model returned empty audio")
        return samples, int(sample_rate)

    def close(self) -> None:
        self.model = None
        self._refs = ReferenceCache(capacity=8)
        try:
            import torch

            torch.cuda.empty_cache()
        except Exception:  # noqa: BLE001
            pass


def _load_reference(path: str):
    """Decode a normalized 24 kHz mono WAV into a float32 array."""
    import numpy as np
    import soundfile

    samples, sample_rate = soundfile.read(path, dtype="float32", always_2d=True)
    mono = samples.mean(axis=1) if samples.shape[1] > 1 else samples[:, 0]
    return np.ascontiguousarray(mono, dtype=np.float32), int(sample_rate)


def _call_supported(fn, kwargs):
    """Call fn, dropping keyword arguments the installed version does not accept."""
    try:
        signature = inspect.signature(fn)
    except (TypeError, ValueError):
        return fn(**kwargs)
    accepted = {name for name in signature.parameters if name != "self"}
    if any(p.kind == inspect.Parameter.VAR_KEYWORD for p in signature.parameters.values()):
        return fn(**kwargs)
    filtered = {k: v for k, v in kwargs.items() if k in accepted}
    dropped = sorted(set(kwargs) - set(filtered))
    if dropped:
        log.warning("installed qwen-tts does not accept %s; parameter(s) ignored", dropped)
    return fn(**filtered)


def _to_float_list(waveform) -> list[float]:
    if waveform is None:
        return []
    if hasattr(waveform, "detach"):
        waveform = waveform.detach().float().cpu().numpy()
    if hasattr(waveform, "reshape"):
        waveform = waveform.reshape(-1)
    return [float(value) for value in waveform]
