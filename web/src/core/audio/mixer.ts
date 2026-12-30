/**
 * Browser-side 48kHz multi-track offline audio mixer:
 *   - Places aligned dubbed cues at translated SRT timestamps (auto-shifting minor overlaps)
 *   - Mixes original audio or AI-separated ambient BGM (deduplicated when originalVolume > 0)
 *   - Applies soft limiter (tanh saturation) to prevent clipping/distortion
 */

import { encodePCMToWav, resampleMono } from "@/core/media/audioExtractor";

export interface CueAudioClip {
	index: number;
	startMs: number;
	pcm: Float32Array;
	sampleRate: number;
}

export interface MixOptions {
	totalDurationMs: number;
	sampleRate?: number; // default 48000
	originalPcm?: Float32Array | null;
	originalVolume: number; // 0..1
	ambientPcm?: Float32Array | null;
	keepAmbientBGM: boolean;
}

export interface MixResult {
	mixedPcm: Float32Array;
	wavBlob: Blob;
	sampleRate: number;
	overlapShifts: number;
}

export function mixTracksOffline(clips: CueAudioClip[], opts: MixOptions): MixResult {
	const sr = opts.sampleRate ?? 48000;
	const totalSamples = Math.max(sr, Math.ceil((opts.totalDurationMs / 1000) * sr));
	const mix = new Float32Array(totalSamples);

	// 1. Background layer: original track OR separated ambient BGM (never both)
	if (opts.originalPcm && opts.originalVolume > 0.001) {
		const gain = Math.min(1, Math.max(0, opts.originalVolume));
		const len = Math.min(totalSamples, opts.originalPcm.length);
		for (let i = 0; i < len; i++) {
			mix[i] = (opts.originalPcm[i] ?? 0) * gain;
		}
	} else if (opts.keepAmbientBGM && opts.ambientPcm) {
		const len = Math.min(totalSamples, opts.ambientPcm.length);
		for (let i = 0; i < len; i++) {
			mix[i] = (opts.ambientPcm[i] ?? 0) * 0.85;
		}
	}

	// 2. Dubbed voice cues placed chronologically with non-overlap guard
	const sorted = [...clips].sort((a, b) => a.startMs - b.startMs);
	let cursorSample = 0;
	let overlapShifts = 0;

	for (const clip of sorted) {
		const pcm48 =
			clip.sampleRate === sr ? clip.pcm : resampleMono(clip.pcm, clip.sampleRate, sr);
		let startSample = Math.max(0, Math.round((clip.startMs / 1000) * sr));
		if (startSample < cursorSample) {
			startSample = cursorSample;
			overlapShifts++;
		}
		for (let i = 0; i < pcm48.length && startSample + i < totalSamples; i++) {
			mix[startSample + i] = (mix[startSample + i] ?? 0) + (pcm48[i] ?? 0);
		}
		cursorSample = startSample + pcm48.length;
	}

	// 3. Soft limiter (prevent clipping > 0dBFS while preserving vocal punch)
	for (let i = 0; i < mix.length; i++) {
		const v = mix[i] ?? 0;
		if (Math.abs(v) > 0.88) {
			mix[i] = Math.tanh(v);
		}
	}

	return {
		mixedPcm: mix,
		wavBlob: encodePCMToWav(mix, sr),
		sampleRate: sr,
		overlapShifts,
	};
}
