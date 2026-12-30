import "fake-indexeddb/auto";
import { describe, expect, it } from "vitest";
import { computeWaveformPeaks, pickReferenceSegments } from "@/core/audio/referencePicker";
import { encodePCMToWav, resampleMono } from "@/core/media/audioExtractor";
import {
	checkStorageQuota,
	createDefaultManifest,
	db,
	listResumableProjects,
	opfs,
	ProjectPaths,
	saveProject,
	updateProjectStage,
} from "@/core/storage/index";
import { segmentWordsToCues } from "@/core/subtitles/sentenceSegmenter";
import { formatSRTTimestamp, parseSRT, serializeSRT } from "@/core/subtitles/srtCodec";

describe("OPFS + IndexedDB checkpoint state machine", () => {
	it("persists project stages and resumes unfinished projects", async () => {
		const manifest = createDefaultManifest("proj_test_1", {
			fileName: "demo.mp4",
			fileSizeBytes: 12_000_000,
			durationMs: 30_000,
			width: 1920,
			height: 1080,
			fps: 30,
			codec: "avc1",
			ext: "mp4",
		});
		await saveProject(manifest);
		const updated = await updateProjectStage("proj_test_1", "transcribed");
		expect(updated?.stage).toBe("transcribed");

		const resumable = await listResumableProjects();
		expect(resumable.some((p) => p.id === "proj_test_1")).toBe(true);

		const quota = await checkStorageQuota(10_000_000);
		expect(quota.sufficient).toBe(true);

		const path = ProjectPaths.ttsCue("proj_test_1", "en", 0);
		await opfs.writeBlob(path, new Uint8Array([1, 2, 3, 4]));
		expect(await opfs.exists(path)).toBe(true);
		await opfs.deleteProject("proj_test_1");
		expect(await opfs.exists(path)).toBe(false);
		await db.projects.delete("proj_test_1");
	});
});

describe("Audio extraction & VAD/SNR reference picker", () => {
	it("selects highest-SNR clean speech window and avoids clipped regions", () => {
		const sr = 16000;
		const totalSec = 14;
		const pcm = new Float32Array(sr * totalSec);
		// 0-3s: quiet noise
		for (let i = 0; i < sr * 3; i++) pcm[i] = 0.002 * Math.sin(i);
		// 3-9s: clean speech-like tone (~0.35 amplitude)
		for (let i = sr * 3; i < sr * 9; i++) {
			pcm[i] = 0.35 * Math.sin((2 * Math.PI * 260 * i) / sr);
		}
		// 9-14s: heavily clipped distortion
		for (let i = sr * 9; i < sr * 14; i++) {
			pcm[i] = i % 2 === 0 ? 1.0 : -1.0;
		}
		const picked = pickReferenceSegments(pcm, sr, { targetDurationMs: 4000, topK: 2 });
		expect(picked.length).toBeGreaterThanOrEqual(1);
		expect(picked[0]?.startMs).toBeGreaterThanOrEqual(2500);
		expect(picked[0]?.endMs).toBeLessThanOrEqual(9500);
		expect((picked[0]?.snrDb ?? 0)).toBeGreaterThan(20);

		const peaks = computeWaveformPeaks(pcm, 32);
		expect(peaks.length).toBe(32);

		const resampled = resampleMono(pcm.subarray(0, 1600), 16000, 24000);
		expect(resampled.length).toBe(2400);
		const wav = encodePCMToWav(resampled, 24000);
		expect(wav.size).toBe(44 + 2400 * 2);
	});
});

describe("Subtitle segmentation & SRT codec", () => {
	it("segments by punctuation and silence gaps and round-trips SRT without BOM", () => {
		const cues = segmentWordsToCues([
			{ text: "Hello", startMs: 100, endMs: 400 },
			{ text: "world.", startMs: 420, endMs: 900 },
			{ text: "This", startMs: 2000, endMs: 2300 },
			{ text: "is", startMs: 2350, endMs: 2550 },
			{ text: "great!", startMs: 2600, endMs: 3200 },
		]);
		expect(cues).toHaveLength(2);
		expect(cues[0]?.text).toBe("Hello world.");
		expect(cues[1]?.text).toBe("This is great!");

		const srt = serializeSRT(cues);
		expect(srt.startsWith("\uFEFF")).toBe(false);
		expect(formatSRTTimestamp(3661_234)).toBe("01:01:01,234");
		const parsed = parseSRT(srt);
		expect(parsed).toHaveLength(2);
		expect(parsed[1]?.text).toBe("This is great!");
	});
});
