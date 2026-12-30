import type { SubtitleCue } from "@/core/storage/db";

/**
 * Formats milliseconds into standard SRT timestamp: HH:MM:SS,mmm
 */
export function formatSRTTimestamp(ms: number): string {
	const safe = Math.max(0, Math.round(ms));
	const hours = Math.floor(safe / 3_600_000);
	const minutes = Math.floor((safe % 3_600_000) / 60_000);
	const seconds = Math.floor((safe % 60_000) / 1000);
	const millis = safe % 1000;
	return `${String(hours).padStart(2, "0")}:${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")},${String(millis).padStart(3, "0")}`;
}

/**
 * Parses an SRT timestamp (HH:MM:SS,mmm or HH:MM:SS.mmm) into milliseconds.
 */
export function parseSRTTimestamp(raw: string): number {
	const m = raw.trim().match(/^(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})$/);
	if (!m) return 0;
	const h = Number(m[1]);
	const min = Number(m[2]);
	const sec = Number(m[3]);
	const ms = Number((m[4] ?? "0").padEnd(3, "0"));
	return h * 3_600_000 + min * 60_000 + sec * 1000 + ms;
}

/**
 * Serializes SubtitleCues to standard UTF-8 (without BOM) SRT string.
 */
export function serializeSRT(cues: SubtitleCue[]): string {
	return cues
		.map((cue, idx) => {
			const num = idx + 1;
			const start = formatSRTTimestamp(cue.startMs);
			const end = formatSRTTimestamp(cue.endMs);
			return `${num}\n${start} --> ${end}\n${cue.text.trim()}`;
		})
		.join("\n\n")
		.concat(cues.length > 0 ? "\n" : "");
}

/**
 * Parses a standard SRT string (stripping any accidental BOM) into SubtitleCues.
 */
export function parseSRT(srt: string): SubtitleCue[] {
	const clean = srt.replace(/^\uFEFF/, "").replace(/\r\n/g, "\n").trim();
	if (!clean) return [];
	const blocks = clean.split(/\n{2,}/);
	const cues: SubtitleCue[] = [];
	for (const block of blocks) {
		const lines = block.split("\n").map((l) => l.trim());
		const timeIdx = lines.findIndex((l) => l.includes("-->"));
		if (timeIdx < 0) continue;
		const timeLine = lines[timeIdx] ?? "";
		const [startRaw, endRaw] = timeLine.split("-->");
		if (!startRaw || !endRaw) continue;
		const text = lines
			.slice(timeIdx + 1)
			.join("\n")
			.trim();
		if (!text) continue;
		cues.push({
			index: cues.length,
			startMs: parseSRTTimestamp(startRaw),
			endMs: parseSRTTimestamp(endRaw),
			text,
		});
	}
	return cues;
}
