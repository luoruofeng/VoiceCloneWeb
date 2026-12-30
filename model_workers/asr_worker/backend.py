"""ASR inference backend supporting mock mode and faster-whisper / Qwen3-ASR."""

from __future__ import annotations

import os
from dataclasses import dataclass
from typing import List


@dataclass
class WordTimestamp:
    text: str
    start_ms: int
    end_ms: int
    confidence: float = 0.96


@dataclass
class TranscribeResult:
    detected_language: str
    words: List[WordTimestamp]


class MockASRBackend:
    """Deterministic CPU-only mock backend for local development and CI."""

    model_version = "mock-asr-v1"

    def transcribe(self, audio_path: str, language_hint: str = "auto") -> TranscribeResult:
        if not os.path.exists(audio_path):
            raise FileNotFoundError(f"audio not found: {audio_path}")
        lang = language_hint if language_hint and language_hint != "auto" else "en"
        sample_words = (
            ["欢迎", "使用", "网页版", "视频", "语音", "转换器", "。"]
            if lang == "zh"
            else ["Welcome", "to", "VoiceClone", "Studio", "for", "instant", "video", "dubbing."]
        )
        words: List[WordTimestamp] = []
        cursor = 200
        for token in sample_words:
            dur = 320
            words.append(WordTimestamp(text=token, start_ms=cursor, end_ms=cursor + dur, confidence=0.97))
            cursor += dur + 40
        return TranscribeResult(detected_language=lang, words=words)


class FasterWhisperBackend:
    """Production ASR backend powered by faster-whisper with word timestamps."""

    def __init__(self, model_size: str = "large-v3-turbo", device: str = "auto", compute_type: str = "float16"):
        from faster_whisper import WhisperModel  # type: ignore

        self.model_version = f"faster-whisper-{model_size}"
        self._model = WhisperModel(model_size, device=device, compute_type=compute_type)

    def transcribe(self, audio_path: str, language_hint: str = "auto") -> TranscribeResult:
        lang_arg = None if not language_hint or language_hint == "auto" else language_hint
        segments, info = self._model.transcribe(audio_path, language=lang_arg, word_timestamps=True)
        words: List[WordTimestamp] = []
        for seg in segments:
            for w in seg.words or []:
                words.append(
                    WordTimestamp(
                        text=w.word.strip(),
                        start_ms=int(w.start * 1000),
                        end_ms=int(w.end * 1000),
                        confidence=float(getattr(w, "probability", 0.95)),
                    )
                )
        return TranscribeResult(detected_language=info.language or (lang_arg or "en"), words=words)


def build_backend():
    mode = os.environ.get("VC_ASR_MODE", "mock").lower()
    if mode == "mock":
        return MockASRBackend()
    model_size = os.environ.get("VC_ASR_MODEL", "large-v3-turbo")
    device = os.environ.get("VC_ASR_DEVICE", "auto")
    compute_type = os.environ.get("VC_ASR_COMPUTE_TYPE", "float16")
    return FasterWhisperBackend(model_size=model_size, device=device, compute_type=compute_type)
