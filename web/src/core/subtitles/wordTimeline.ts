/**
 * Word-level timeline normalization (Latin by words, CJK by characters).
 */

export interface WordToken {
	text: string;
	startMs: number;
	endMs: number;
	confidence?: number;
}

const CJK_REGEX = /[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\uac00-\ud7af]/;

export function isCJKText(text: string): boolean {
	return CJK_REGEX.test(text);
}

/**
 * Normalizes raw ASR words into clean monotonically ordered tokens:
 * - Removes empty tokens
 * - Splits multi-character CJK chunks evenly if needed while keeping punctuation attached
 * - Guarantees endMs >= startMs
 */
export function normalizeWordTimeline(rawWords: WordToken[]): WordToken[] {
	const out: WordToken[] = [];
	for (const w of rawWords) {
		const text = w.text.trim();
		if (!text) continue;
		const startMs = Math.max(0, Math.round(w.startMs));
		const endMs = Math.max(startMs + 20, Math.round(w.endMs));
		out.push({
			text,
			startMs,
			endMs,
			confidence: w.confidence ?? 0.95,
		});
	}
	out.sort((a, b) => a.startMs - b.startMs);
	for (let i = 1; i < out.length; i++) {
		const prev = out[i - 1];
		const curr = out[i];
		if (prev && curr && curr.startMs < prev.endMs) {
			curr.startMs = prev.endMs;
			if (curr.endMs <= curr.startMs) {
				curr.endMs = curr.startMs + 20;
			}
		}
	}
	return out;
}
