import type { SubtitleCue } from "@/core/storage/db";
import { isCJKText, normalizeWordTimeline, type WordToken } from "./wordTimeline";

export interface SegmenterOptions {
	pauseBreakMs?: number; // Priority 2: long silence gap (default 700ms)
	maxDurationMs?: number; // Priority 3: max cue duration (default 6500ms)
	maxCharsCJK?: number; // Priority 3: display cap for CJK (default 22)
	maxCharsLatin?: number; // Priority 3: display cap for Latin (default 68)
	minDurationMs?: number; // Priority 4: merge overly short cues (default 750ms)
	minChars?: number; // Priority 4: min chars before merging (default 3)
}

const SENTENCE_END_RE = /[.!?。！？…]$/;

function joinTokens(tokens: WordToken[]): string {
	let result = "";
	for (const tok of tokens) {
		if (!result) {
			result = tok.text;
			continue;
		}
		const prevCJK = isCJKText(result.slice(-1));
		const nextCJK = isCJKText(tok.text.charAt(0));
		const startsPunct = /^[,.;:!?，。！？；：、]/.test(tok.text);
		if (prevCJK || nextCJK || startsPunct) {
			result += tok.text;
		} else {
			result += ` ${tok.text}`;
		}
	}
	return result.trim();
}

/**
 * 4-level priority subtitle sentence segmenter ported from iOS SentenceSegmenter:
 *   1. Sentence-ending punctuation (. ! ? 。 ！ ？)
 *   2. Long silence gap (> pauseBreakMs)
 *   3. Display length & duration upper bounds
 *   4. Merge overly short trailing/adjacent lines
 */
export function segmentWordsToCues(
	rawWords: WordToken[],
	options: SegmenterOptions = {},
): SubtitleCue[] {
	const words = normalizeWordTimeline(rawWords);
	if (words.length === 0) return [];

	const pauseBreakMs = options.pauseBreakMs ?? 700;
	const maxDurationMs = options.maxDurationMs ?? 6500;
	const maxCharsCJK = options.maxCharsCJK ?? 22;
	const maxCharsLatin = options.maxCharsLatin ?? 68;
	const minDurationMs = options.minDurationMs ?? 750;
	const minChars = options.minChars ?? 3;

	const draft: Array<{ tokens: WordToken[]; startMs: number; endMs: number; text: string }> = [];
	let current: WordToken[] = [];

	const flush = () => {
		if (current.length === 0) return;
		const first = current[0];
		const last = current[current.length - 1];
		if (!first || !last) return;
		draft.push({
			tokens: current,
			startMs: first.startMs,
			endMs: last.endMs,
			text: joinTokens(current),
		});
		current = [];
	};

	for (let i = 0; i < words.length; i++) {
		const tok = words[i];
		if (!tok) continue;

		if (current.length > 0) {
			const prev = current[current.length - 1];
			const first = current[0];
			if (prev && first) {
				const gap = tok.startMs - prev.endMs;
				const candidateText = joinTokens([...current, tok]);
				const maxChars = isCJKText(candidateText) ? maxCharsCJK : maxCharsLatin;
				const candidateDuration = tok.endMs - first.startMs;

				// Priority 2: long silence gap
				if (gap >= pauseBreakMs) {
					flush();
				}
				// Priority 3: display length or max duration exceeded
				else if (candidateText.length > maxChars || candidateDuration > maxDurationMs) {
					flush();
				}
			}
		}

		current.push(tok);

		// Priority 1: sentence-ending punctuation
		if (SENTENCE_END_RE.test(tok.text)) {
			flush();
		}
	}
	flush();

	// Priority 4: merge overly short lines into neighbor if combined duration stays reasonable
	const merged: typeof draft = [];
	for (const seg of draft) {
		const dur = seg.endMs - seg.startMs;
		const prev = merged[merged.length - 1];
		if (
			prev &&
			(dur < minDurationMs || seg.text.length < minChars) &&
			seg.endMs - prev.startMs <= maxDurationMs
		) {
			prev.tokens = [...prev.tokens, ...seg.tokens];
			prev.endMs = seg.endMs;
			prev.text = joinTokens(prev.tokens);
		} else {
			merged.push({ ...seg });
		}
	}

	return merged.map((seg, idx) => ({
		index: idx,
		startMs: seg.startMs,
		endMs: seg.endMs,
		text: seg.text,
		speakerId: "S1",
	}));
}
