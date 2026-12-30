/**
 * Browser-side intelligent reference voice picker mirroring iOS VAD + adaptive noise floor
 * + SNR + clipping detection. Runs in pure TypeScript with zero backend calls.
 */

export interface ReferenceCandidate {
	startMs: number;
	endMs: number;
	durationMs: number;
	snrDb: number;
	speechRatio: number;
	clippingRatio: number;
	score: number;
}

export interface PickerOptions {
	minDurationMs?: number; // default 3000ms
	maxDurationMs?: number; // default 10000ms
	targetDurationMs?: number; // default 6000ms
	topK?: number; // default 3
}

const FRAME_MS = 20;

/**
 * Evaluates frame-level energy, estimates adaptive noise floor (15th percentile),
 * detects clipping, and ranks Top-K cleanest 3-10s speech windows.
 */
export function pickReferenceSegments(
	pcm: Float32Array,
	sampleRate: number,
	options: PickerOptions = {},
): ReferenceCandidate[] {
	const minDur = options.minDurationMs ?? 3000;
	const maxDur = options.maxDurationMs ?? 10000;
	const targetDur = options.targetDurationMs ?? 6000;
	const topK = options.topK ?? 3;

	const frameSize = Math.max(1, Math.floor((sampleRate * FRAME_MS) / 1000));
	const totalFrames = Math.floor(pcm.length / frameSize);
	if (totalFrames === 0) return [];

	const energies = new Float32Array(totalFrames);
	const clips = new Float32Array(totalFrames);

	for (let f = 0; f < totalFrames; f++) {
		const start = f * frameSize;
		let sumSq = 0;
		let clipCount = 0;
		for (let i = 0; i < frameSize; i++) {
			const v = pcm[start + i] ?? 0;
			sumSq += v * v;
			if (Math.abs(v) >= 0.985) clipCount++;
		}
		energies[f] = Math.sqrt(sumSq / frameSize);
		clips[f] = clipCount / frameSize;
	}

	// Adaptive noise floor: 15th percentile of frame RMS energies
	const sorted = Array.from(energies).sort((a, b) => a - b);
	const noiseFloor = Math.max(1e-5, sorted[Math.floor(sorted.length * 0.15)] ?? 1e-5);
	const speechThreshold = Math.max(noiseFloor * 2.2, 0.015);

	const totalMs = totalFrames * FRAME_MS;
	const windowMs = Math.min(maxDur, Math.max(minDur, Math.min(targetDur, totalMs)));
	const windowFrames = Math.max(1, Math.floor(windowMs / FRAME_MS));
	const stepFrames = Math.max(1, Math.floor(500 / FRAME_MS)); // 500ms hop

	const candidates: ReferenceCandidate[] = [];
	for (let startF = 0; startF + windowFrames <= totalFrames; startF += stepFrames) {
		let speechFrames = 0;
		let speechEnergySum = 0;
		let clipSum = 0;

		for (let f = startF; f < startF + windowFrames; f++) {
			const e = energies[f] ?? 0;
			if (e >= speechThreshold) {
				speechFrames++;
				speechEnergySum += e;
			}
			clipSum += clips[f] ?? 0;
		}

		const speechRatio = speechFrames / windowFrames;
		const clippingRatio = clipSum / windowFrames;
		const avgSpeech = speechFrames > 0 ? speechEnergySum / speechFrames : noiseFloor;
		const snrDb = 20 * Math.log10(Math.max(avgSpeech, 1e-5) / noiseFloor);

		// Score rewards high SNR, steady speech presence, and zero clipping
		const speechFit = Math.min(1, speechRatio);
		const clipPenalty = clippingRatio > 0.02 ? clippingRatio * 80 : 0;
		const score = Math.max(0, snrDb * 1.6 + speechFit * 25 - clipPenalty);

		candidates.push({
			startMs: startF * FRAME_MS,
			endMs: (startF + windowFrames) * FRAME_MS,
			durationMs: windowFrames * FRAME_MS,
			snrDb: Math.round(snrDb * 10) / 10,
			speechRatio: Math.round(speechRatio * 100) / 100,
			clippingRatio: Math.round(clippingRatio * 1000) / 1000,
			score: Math.round(score * 10) / 10,
		});
	}

	candidates.sort((a, b) => b.score - a.score);

	// Non-maximum suppression: pick topK non-overlapping windows
	const picked: ReferenceCandidate[] = [];
	for (const cand of candidates) {
		const overlaps = picked.some(
			(p) => Math.max(p.startMs, cand.startMs) < Math.min(p.endMs, cand.endMs),
		);
		if (!overlaps) {
			picked.push(cand);
			if (picked.length >= topK) break;
		}
	}
	return picked;
}

/**
 * Downsamples PCM into N peak amplitude bars [0..1] for 60fps Canvas waveform rendering.
 */
export function computeWaveformPeaks(pcm: Float32Array, barCount = 160): Float32Array {
	const peaks = new Float32Array(barCount);
	if (pcm.length === 0 || barCount <= 0) return peaks;
	const block = Math.max(1, Math.floor(pcm.length / barCount));
	let maxPeak = 1e-4;
	for (let b = 0; b < barCount; b++) {
		const start = b * block;
		const end = Math.min(pcm.length, start + block);
		let peak = 0;
		for (let i = start; i < end; i++) {
			const v = Math.abs(pcm[i] ?? 0);
			if (v > peak) peak = v;
		}
		peaks[b] = peak;
		if (peak > maxPeak) maxPeak = peak;
	}
	for (let b = 0; b < barCount; b++) {
		peaks[b] = Math.min(1, (peaks[b] ?? 0) / maxPeak);
	}
	return peaks;
}
