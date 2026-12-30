import { describe, expect, it } from "vitest";
import { mixTracksOffline } from "@/core/audio/mixer";
import {
	alignCueAudio,
	calculateStretchRate,
	timeStretchPitchPreserving,
	validateAudioIntegrity,
} from "@/core/audio/stretcher";
import { buildFilterFragmentShader, scopeToUniform } from "@/core/media/webglFilters";
import { VIDEO_FILTERS } from "@/design-system/tokens";

describe("AudioIntegrityValidator, AudioRateCalculator & WSOLA time-stretch", () => {
	it("validates non-empty, non-silent audio >= 0.05s", () => {
		const sr = 24000;
		const validPcm = new Float32Array(sr);
		for (let i = 0; i < sr; i++) validPcm[i] = 0.25 * Math.sin((2 * Math.PI * 220 * i) / sr);
		expect(validateAudioIntegrity(validPcm, sr).valid).toBe(true);
		expect(validateAudioIntegrity(new Float32Array(100), sr).valid).toBe(false);
		expect(validateAudioIntegrity(new Float32Array(sr), sr).valid).toBe(false);
	});

	it("computes stretch rate with 50ms tolerance and 2.0x cap", () => {
		expect(calculateStretchRate(1.02, 1.0).needsStretch).toBe(false);
		const plan1 = calculateStretchRate(1.5, 1.0);
		expect(plan1.needsStretch).toBe(true);
		expect(plan1.rate).toBeGreaterThan(1.5);
		expect(plan1.rate).toBeLessThanOrEqual(2.0);

		const capped = calculateStretchRate(5.0, 1.0);
		expect(capped.rate).toBe(2.0);
		expect(capped.needsTrim).toBe(true);
	});

	it("stretches and aligns audio within target duration without NaN", () => {
		const sr = 24000;
		const pcm = new Float32Array(sr * 2); // 2.0s
		for (let i = 0; i < pcm.length; i++) pcm[i] = 0.3 * Math.sin((2 * Math.PI * 300 * i) / sr);
		const stretched = timeStretchPitchPreserving(pcm, sr, 1.5);
		expect(stretched.length).toBeLessThan(pcm.length);
		expect(Number.isFinite(stretched[100])).toBe(true);

		const { aligned } = alignCueAudio(pcm, sr, 1.0);
		expect(aligned.length).toBeLessThanOrEqual(Math.ceil(1.06 * sr));
	});
});

describe("Offline 48kHz multi-track mixer", () => {
	it("shifts overlapping cues and soft-limits peaks", () => {
		const sr = 48000;
		const clip = new Float32Array(sr); // 1.0s
		clip.fill(0.8);
		const res = mixTracksOffline(
			[
				{ index: 0, startMs: 0, pcm: clip, sampleRate: sr },
				{ index: 1, startMs: 500, pcm: clip, sampleRate: sr }, // overlaps clip 0
			],
			{
				totalDurationMs: 3000,
				sampleRate: sr,
				originalPcm: clip,
				originalVolume: 0.5,
				keepAmbientBGM: false,
			},
		);
		expect(res.overlapShifts).toBe(1);
		expect(res.wavBlob.size).toBeGreaterThan(44);
		// Soft limiter guarantees amplitude stays <= 1.0
		let maxAmp = 0;
		for (let i = 0; i < res.mixedPcm.length; i += 64) {
			maxAmp = Math.max(maxAmp, Math.abs(res.mixedPcm[i] ?? 0));
		}
		expect(maxAmp).toBeLessThanOrEqual(1.0);
	});
});

describe("WebGL2 9-filter shaders", () => {
	it("generates valid GLSL 300 es fragment shaders for all 9 styles and 3 scopes", () => {
		expect(VIDEO_FILTERS).toHaveLength(9);
		for (const f of VIDEO_FILTERS) {
			const src = buildFilterFragmentShader(f.id);
			expect(src).toContain("#version 300 es");
			expect(src).toContain("u_scope");
		}
		expect(scopeToUniform("fullFrame")).toBe(0);
		expect(scopeToUniform("personOnly")).toBe(1);
		expect(scopeToUniform("backgroundOnly")).toBe(2);
	});
});
