/**
 * Browser-side audio integrity validator, rate calculator (ported from iOS AudioRateCalculator),
 * trailing silence trimmer, and pitch-preserving WSOLA time-stretcher (<= 2.0x).
 */

export interface StretchPlan {
	rate: number; // 1.0 = no stretch, up to 2.0
	needsStretch: boolean;
	needsTrim: boolean;
	targetDurationSec: number;
}

export interface IntegrityCheck {
	valid: boolean;
	durationSec: number;
	reason?: string;
}

/**
 * Port of iOS AudioIntegrityValidator: non-empty PCM and duration >= 0.05s.
 */
export function validateAudioIntegrity(pcm: Float32Array, sampleRate: number): IntegrityCheck {
	if (!pcm || pcm.length === 0 || sampleRate <= 0) {
		return { valid: false, durationSec: 0, reason: "empty audio buffer" };
	}
	const durationSec = pcm.length / sampleRate;
	if (durationSec < 0.05) {
		return { valid: false, durationSec, reason: "duration below 0.05s minimum" };
	}
	let peak = 0;
	for (let i = 0; i < pcm.length; i += 8) {
		const a = Math.abs(pcm[i] ?? 0);
		if (a > peak) peak = a;
	}
	if (peak < 1e-5) {
		return { valid: false, durationSec, reason: "completely silent audio" };
	}
	return { valid: true, durationSec };
}

/**
 * Port of iOS AudioRateCalculator:
 *   target = max(cueDuration, 0.3s)
 *   if audioDuration <= target + 0.05s -> rate = 1.0
 *   raw = (audioDuration / target) * 1.03
 *   rate = min(2.0, raw)
 *   needsTrim = audioDuration / rate > target + 0.05s
 */
export function calculateStretchRate(audioDurationSec: number, cueDurationSec: number): StretchPlan {
	const target = Math.max(cueDurationSec, 0.3);
	const tolerance = 0.05;
	if (audioDurationSec <= target + tolerance) {
		return {
			rate: 1.0,
			needsStretch: false,
			needsTrim: false,
			targetDurationSec: target,
		};
	}
	const raw = (audioDurationSec / target) * 1.03;
	const rate = Math.min(2.0, Math.max(1.0, raw));
	const stretchedDuration = audioDurationSec / rate;
	return {
		rate: Math.round(rate * 1000) / 1000,
		needsStretch: rate > 1.01,
		needsTrim: stretchedDuration > target + tolerance,
		targetDurationSec: target,
	};
}

/**
 * Trims trailing silence below threshold while preserving a gentle 15ms fade-out.
 */
export function trimTrailingSilence(
	pcm: Float32Array,
	sampleRate: number,
	threshold = 0.008,
): Float32Array {
	let end = pcm.length;
	while (end > 0 && Math.abs(pcm[end - 1] ?? 0) < threshold) {
		end--;
	}
	const pad = Math.min(pcm.length - end, Math.floor(sampleRate * 0.02));
	const finalLen = Math.max(1, end + pad);
	return pcm.slice(0, finalLen);
}

/**
 * Pitch-preserving WSOLA (Waveform Similarity Overlap-Add) time-scale modification.
 * Speeds up audio by `rate` (1.0 .. 2.0) without shifting vocal pitch or formants.
 */
export function timeStretchPitchPreserving(
	input: Float32Array,
	sampleRate: number,
	rate: number,
): Float32Array {
	if (rate <= 1.01 || input.length < 1024) {
		return input.slice();
	}
	const clampedRate = Math.min(2.0, Math.max(1.0, rate));
	const winSize = Math.max(256, Math.round(sampleRate * 0.03)); // 30ms Hann window
	const synthHop = Math.floor(winSize / 2);
	const analysisHop = Math.round(synthHop * clampedRate);
	const searchRadius = Math.floor(synthHop / 2);

	const outLen = Math.max(winSize, Math.ceil(input.length / clampedRate));
	const output = new Float32Array(outLen + winSize);
	const norm = new Float32Array(outLen + winSize);

	// Precompute Hann window
	const hann = new Float32Array(winSize);
	for (let i = 0; i < winSize; i++) {
		hann[i] = 0.5 * (1 - Math.cos((2 * Math.PI * i) / (winSize - 1)));
	}

	let inPos = 0;
	let outPos = 0;

	while (inPos + winSize <= input.length && outPos + winSize <= output.length) {
		// Find best overlap offset within searchRadius to prevent phase cancellation
		let bestOffset = 0;
		if (outPos > 0) {
			let bestCorr = -Infinity;
			for (let delta = -searchRadius; delta <= searchRadius; delta += 4) {
				const cand = inPos + delta;
				if (cand < 0 || cand + synthHop > input.length) continue;
				let corr = 0;
				for (let k = 0; k < synthHop; k += 4) {
					corr += (output[outPos + k] ?? 0) * (input[cand + k] ?? 0);
				}
				if (corr > bestCorr) {
					bestCorr = corr;
					bestOffset = delta;
				}
			}
		}

		const srcStart = Math.max(0, Math.min(input.length - winSize, inPos + bestOffset));
		for (let i = 0; i < winSize; i++) {
			const w = hann[i] ?? 0;
			output[outPos + i] = (output[outPos + i] ?? 0) + (input[srcStart + i] ?? 0) * w;
			norm[outPos + i] = (norm[outPos + i] ?? 0) + w;
		}
		inPos += analysisHop;
		outPos += synthHop;
	}

	const trimmed = new Float32Array(Math.min(outLen, outPos + synthHop));
	for (let i = 0; i < trimmed.length; i++) {
		const n = norm[i] ?? 0;
		trimmed[i] = n > 1e-4 ? (output[i] ?? 0) / n : 0;
	}
	return trimmed;
}

/**
 * Full alignment pass for one dubbed cue: trim silence -> compute stretch rate ->
 * WSOLA stretch -> hard-cap with fade-out if still exceeding target duration.
 */
export function alignCueAudio(
	pcm: Float32Array,
	sampleRate: number,
	cueDurationSec: number,
): { aligned: Float32Array; plan: StretchPlan } {
	const cleaned = trimTrailingSilence(pcm, sampleRate);
	const plan = calculateStretchRate(cleaned.length / sampleRate, cueDurationSec);
	let result = plan.needsStretch
		? timeStretchPitchPreserving(cleaned, sampleRate, plan.rate)
		: cleaned;

	const maxSamples = Math.max(1, Math.floor((plan.targetDurationSec + 0.05) * sampleRate));
	if (result.length > maxSamples) {
		result = result.slice(0, maxSamples);
		const fadeLen = Math.min(result.length, Math.floor(sampleRate * 0.025));
		for (let i = 0; i < fadeLen; i++) {
			const idx = result.length - fadeLen + i;
			result[idx] = (result[idx] ?? 0) * (1 - i / fadeLen);
		}
	}
	return { aligned: result, plan };
}
