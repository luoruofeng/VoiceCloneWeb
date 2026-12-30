import { apiClient, authHeaders, notifyCancelJob } from "@/api/client";
import { mixTracksOffline, type CueAudioClip } from "@/core/audio/mixer";
import { alignCueAudio, validateAudioIntegrity } from "@/core/audio/stretcher";
import { encodePCMToWav, sliceReferenceWav } from "@/core/media/audioExtractor";
import {
	opfs,
	ProjectPaths,
	type ProjectManifest,
	type ProjectStage,
	saveProject,
	stageIndex,
} from "@/core/storage";
import { segmentWordsToCues } from "@/core/subtitles/sentenceSegmenter";

export interface PipelineProgress {
	stage: ProjectStage;
	percent: number;
	message: string;
	etaSeconds?: number;
	activeLang?: string;
}

const BATCH_SIZE = 40;
const MAX_CUE_RETRIES = 3;

function decodeWavBufferToFloat32(buf: ArrayBuffer): { pcm: Float32Array; sampleRate: number } {
	if (buf.byteLength < 44) {
		return { pcm: new Float32Array(0), sampleRate: 24000 };
	}
	const view = new DataView(buf);
	const sampleRate = view.getUint32(24, true) || 24000;
	const pcmBytes = buf.byteLength - 44;
	const samples = Math.floor(pcmBytes / 2);
	const out = new Float32Array(samples);
	for (let i = 0; i < samples; i++) {
		out[i] = view.getInt16(44 + i * 2, true) / 32768;
	}
	return { pcm: out, sampleRate };
}

/**
 * Full browser-side pipeline orchestrator:
 *   transcribed -> translated -> voiced (SSE + batching + checkpoint) -> aligned -> mixed
 * Supports abort/cancellation (notifying backend via keepalive) and checkpoint resume.
 */
export class PipelineOrchestrator {
	private activeJobIds = new Set<string>();

	cancelAll(): void {
		for (const jobId of this.activeJobIds) {
			notifyCancelJob(jobId);
		}
		this.activeJobIds.clear();
	}

	async run(
		manifest: ProjectManifest,
		pcm48k: Float32Array | null,
		onProgress: (p: PipelineProgress) => void,
		signal: AbortSignal,
	): Promise<ProjectManifest> {
		let current = structuredClone(manifest);
		const headers = await authHeaders();
		const startedAt = Date.now();

		const checkAbort = () => {
			if (signal.aborted) {
				this.cancelAll();
				throw new Error("Pipeline cancelled by user");
			}
		};

		// 1. Optional Ambient Separation (when user checked keepAmbientBGM)
		if (current.audioMix.keepAmbientBGM && !(await opfs.exists(ProjectPaths.ambientAudio(current.id)))) {
			checkAbort();
			onProgress({ stage: "configured", percent: 8, message: "正在 AI 分离人声与背景环境音..." });
			const uploadBlob = await opfs.readBlob(ProjectPaths.uploadAudio(current.id), "audio/wav");
			const fd = new FormData();
			fd.append("file", uploadBlob, "audio.wav");
			const sepRes = await fetch("/v1/audio/separate", {
				method: "POST",
				headers,
				body: fd,
				signal,
			});
			if (sepRes.ok) {
				const sepCreated = (await sepRes.json()) as { task_id: string };
				for (let i = 0; i < 60; i++) {
					checkAbort();
					const poll = await fetch(`/v1/audio/separate/${sepCreated.task_id}`, { headers, signal });
					const state = (await poll.json()) as { status: string; ambient_url?: string };
					if (state.status === "succeeded" && state.ambient_url) {
						const amb = await fetch(state.ambient_url, { headers, signal });
						if (amb.ok) {
							await opfs.writeBlob(ProjectPaths.ambientAudio(current.id), await amb.arrayBuffer());
						}
						break;
					}
					if (state.status === "failed") break;
					await new Promise((r) => setTimeout(r, 250));
				}
			}
		}

		// 2. Stage: Transcribed (POST /v1/asr -> Word Timeline -> SentenceSegmenter)
		if (stageIndex(current.stage) < stageIndex("transcribed") || current.sourceCues.length === 0) {
			checkAbort();
			onProgress({ stage: "transcribed", percent: 18, message: "正在上传压缩音轨并进行词级语音识别..." });
			const uploadBlob = await opfs.readBlob(ProjectPaths.uploadAudio(current.id), "audio/wav");
			const fd = new FormData();
			fd.append("file", uploadBlob, "upload_16k.wav");
			fd.append("language_hint", current.sourceLang);

			const asrResp = await fetch("/v1/asr", {
				method: "POST",
				headers,
				body: fd,
				signal,
			});
			if (!asrResp.ok) throw new Error(`ASR failed (${asrResp.status})`);
			const { task_id: taskId } = (await asrResp.json()) as { task_id: string };

			let words: Array<{ text: string; start_ms: number; end_ms: number; confidence?: number }> = [];
			let detectedLang = current.sourceLang;
			for (let attempt = 0; attempt < 120; attempt++) {
				checkAbort();
				const poll = await fetch(`/v1/asr/${taskId}`, { headers, signal });
				const task = (await poll.json()) as {
					status: string;
					detected_language?: string;
					words?: typeof words;
					error?: string;
				};
				if (task.status === "succeeded") {
					words = task.words ?? [];
					detectedLang = task.detected_language ?? detectedLang;
					break;
				}
				if (task.status === "failed") throw new Error(task.error ?? "ASR failed");
				await new Promise((r) => setTimeout(r, 250));
			}

			const cues = segmentWordsToCues(
				words.map((w) => ({
					text: w.text,
					startMs: w.start_ms,
					endMs: w.end_ms,
					confidence: w.confidence,
				})),
			);

			// Optional multi-speaker diarization (S1..S4)
			if (current.speakerCountMode !== 1 && cues.length > 0) {
				const maxSpeakers = current.speakerCountMode === "auto" ? 4 : current.speakerCountMode;
				const { data: diaData } = await apiClient.POST("/v1/diarize", {
					headers,
					body: {
						max_speakers: maxSpeakers,
						segments: cues.map((c) => ({ index: c.index, start_ms: c.startMs, end_ms: c.endMs })),
					},
				});
				if (diaData?.segments) {
					for (const seg of diaData.segments) {
						const cue = cues[seg.index ?? -1];
						if (cue && seg.speaker_id) cue.speakerId = seg.speaker_id;
					}
				}
			}

			current = {
				...current,
				detectedSourceLang: detectedLang,
				sourceCues: cues,
				stage: "transcribed",
			};
			await saveProject(current);
		}

		// 3. Stage: Translated (POST /v1/translate)
		if (stageIndex(current.stage) < stageIndex("translated")) {
			checkAbort();
			onProgress({ stage: "translated", percent: 34, message: "正在执行字幕规整与多语种上下文翻译..." });
			const { data, error } = await apiClient.POST("/v1/translate", {
				headers,
				body: {
					source_lang: current.detectedSourceLang ?? current.sourceLang,
					target_langs: current.targetLangs,
					normalize_source: current.normalizeSource,
					mode: current.translationMode,
					lines: current.sourceCues.map((c) => ({ index: c.index, text: c.text })),
				},
			});
			if (error || !data?.translations) {
				throw new Error("Subtitle translation failed");
			}

			if (data.normalized_source_lines) {
				for (const nl of data.normalized_source_lines) {
					const idx = nl.index ?? -1;
					if (current.sourceCues[idx] && nl.text) {
						current.sourceCues[idx].text = nl.text;
					}
				}
			}

			for (const lang of current.targetLangs) {
				const tr = data.translations[lang];
				const existingPlan = current.plans[lang];
				const translatedCues = current.sourceCues.map((src, idx) => ({
					...src,
					text: tr?.lines?.[idx]?.text ?? src.text,
				}));
				current.plans[lang] = {
					lang,
					stage: "translated",
					voiceMode: existingPlan?.voiceMode ?? "clone",
					presetVoiceId: existingPlan?.presetVoiceId ?? "preset_en_female_clear",
					voiceId: existingPlan?.voiceId,
					completedCues: existingPlan?.completedCues ?? 0,
					totalCues: translatedCues.length,
					emptyTranslations: tr?.empty_count ?? 0,
					stretchedCues: 0,
					trimmedCues: 0,
					translatedCues,
					usedVoiceClone: (existingPlan?.voiceMode ?? "clone") === "clone",
				};
			}
			current.stage = "translated";
			await saveProject(current);
		}

		// 4. Upload Reference Voice if any target language uses "clone"
		const needsClone = current.targetLangs.some(
			(lang) => (current.plans[lang]?.voiceMode ?? "clone") === "clone",
		);
		let uploadedVoiceId = current.references[0]?.uploadedVoiceId;
		if (needsClone && !uploadedVoiceId && pcm48k) {
			checkAbort();
			onProgress({ stage: "voiced", percent: 42, message: "正在上传 3–10s 参考人声进行零样本克隆..." });
			const ref = current.references[0] ?? {
				speakerId: "S1",
				startMs: 0,
				endMs: Math.min(6000, current.video.durationMs),
				transcript: "",
			};
			const refWav = sliceReferenceWav(pcm48k, 48000, ref.startMs, ref.endMs);
			const fd = new FormData();
			fd.append("file", refWav, "reference.wav");
			fd.append("name", `${current.title}-S1`);
			if (ref.transcript) fd.append("transcript", ref.transcript);
			const vRes = await fetch("/v1/voices", { method: "POST", headers, body: fd, signal });
			if (vRes.ok) {
				const vData = (await vRes.json()) as { voice_id: string };
				uploadedVoiceId = vData.voice_id;
				current.references = [{ ...ref, uploadedVoiceId }];
				await saveProject(current);
			}
		}

		// 5. Stage: Voiced (Batched POST /v1/jobs + SSE + OPFS Checkpoint Resume)
		const totalLangs = Math.max(1, current.targetLangs.length);
		let cuesCompletedGlobal = 0;
		const totalCuesGlobal = current.targetLangs.reduce(
			(sum, l) => sum + (current.plans[l]?.translatedCues.length ?? 0),
			0,
		);

		for (let lIdx = 0; lIdx < current.targetLangs.length; lIdx++) {
			const lang = current.targetLangs[lIdx];
			if (!lang) continue;
			const plan = current.plans[lang];
			if (!plan) continue;

			// Determine which cues are NOT yet cached in OPFS (checkpoint resume!)
			const pendingIndices: number[] = [];
			for (const cue of plan.translatedCues) {
				const path = ProjectPaths.ttsCue(current.id, lang, cue.index, "wav");
				if (await opfs.exists(path)) {
					cuesCompletedGlobal++;
				} else {
					pendingIndices.push(cue.index);
				}
			}

			// Submit pending cues in batches of 40
			for (let offset = 0; offset < pendingIndices.length; offset += BATCH_SIZE) {
				checkAbort();
				const batchIndices = pendingIndices.slice(offset, offset + BATCH_SIZE);
				const batchTexts = batchIndices.map((idx) => plan.translatedCues[idx]?.text ?? "");
				const useClone = plan.voiceMode === "clone" && Boolean(uploadedVoiceId);

				const jobResp = await fetch("/v1/jobs", {
					method: "POST",
					headers: { ...headers, "Content-Type": "application/json" },
					body: JSON.stringify({
						voice_type: useClone ? "clone" : "preset",
						voice_id: useClone ? uploadedVoiceId : undefined,
						preset_voice_id: !useClone ? plan.presetVoiceId ?? "preset_en_female_clear" : undefined,
						language: lang,
						format: "wav",
						texts: batchTexts,
					}),
					signal,
				});
				if (!jobResp.ok) throw new Error(`Job submission failed (${jobResp.status})`);
				const { job_id: jobId } = (await jobResp.json()) as { job_id: string };
				this.activeJobIds.add(jobId);

				// Consume SSE stream and immediately fetch each finished audio segment
				await this.consumeJobSSE(
					jobId,
					headers,
					async (itemIdx, audioUrl) => {
						const cueIndex = batchIndices[itemIdx];
						if (cueIndex === undefined || !audioUrl) return;
						for (let attempt = 0; attempt < MAX_CUE_RETRIES; attempt++) {
							const audioRes = await fetch(audioUrl, { headers, signal });
							if (audioRes.ok) {
								await opfs.writeBlob(
									ProjectPaths.ttsCue(current.id, lang, cueIndex, "wav"),
									await audioRes.arrayBuffer(),
								);
								cuesCompletedGlobal++;
								const elapsedSec = Math.max(0.5, (Date.now() - startedAt) / 1000);
								const rate = cuesCompletedGlobal / elapsedSec;
								const remaining = Math.max(0, totalCuesGlobal - cuesCompletedGlobal);
								const etaSeconds = rate > 0 ? Math.round(remaining / rate) : undefined;
								const pct = 45 + Math.round((cuesCompletedGlobal / Math.max(1, totalCuesGlobal)) * 30);
								onProgress({
									stage: "voiced",
									percent: pct,
									activeLang: lang,
									etaSeconds,
									message: `[${lang.toUpperCase()}] 已合成 ${cuesCompletedGlobal}/${totalCuesGlobal} 句配音`,
								});
								break;
							}
						}
					},
					signal,
				);
				this.activeJobIds.delete(jobId);
			}

			plan.completedCues = plan.translatedCues.length;
			plan.stage = "voiced";
			await saveProject(current);

			// 6. Stage: Aligned (Integrity Check + Pitch-Preserving WSOLA Time-Stretch)
			checkAbort();
			onProgress({
				stage: "aligned",
				percent: 78 + Math.round((lIdx / totalLangs) * 8),
				activeLang: lang,
				message: `[${lang.toUpperCase()}] 正在浏览器端执行变速不变调时长对齐...`,
			});

			const clips: CueAudioClip[] = [];
			let stretched = 0;
			let trimmed = 0;

			for (const cue of plan.translatedCues) {
				const rawBuf = await opfs.readArrayBuffer(ProjectPaths.ttsCue(current.id, lang, cue.index, "wav"));
				const { pcm, sampleRate } = decodeWavBufferToFloat32(rawBuf);
				const check = validateAudioIntegrity(pcm, sampleRate);
				if (!check.valid) continue;
				const cueDurSec = Math.max(0.3, (cue.endMs - cue.startMs) / 1000);
				const { aligned, plan: stretchPlan } = alignCueAudio(pcm, sampleRate, cueDurSec);
				if (stretchPlan.needsStretch) stretched++;
				if (stretchPlan.needsTrim) trimmed++;
				await opfs.writeBlob(
					ProjectPaths.alignedCue(current.id, lang, cue.index),
					encodePCMToWav(aligned, sampleRate),
				);
				clips.push({ index: cue.index, startMs: cue.startMs, pcm: aligned, sampleRate });
			}

			plan.stretchedCues = stretched;
			plan.trimmedCues = trimmed;
			plan.stage = "aligned";

			// 7. Stage: Mixed (48kHz Multi-track Offline Mix + Soft Limiter)
			checkAbort();
			onProgress({
				stage: "mixed",
				percent: 88 + Math.round(((lIdx + 1) / totalLangs) * 10),
				activeLang: lang,
				message: `[${lang.toUpperCase()}] 正在浏览器端执行 48kHz 多轨混音与防爆音限幅...`,
			});

			let ambientPcm: Float32Array | null = null;
			if (current.audioMix.keepAmbientBGM && (await opfs.exists(ProjectPaths.ambientAudio(current.id)))) {
				const ambBuf = await opfs.readArrayBuffer(ProjectPaths.ambientAudio(current.id));
				ambientPcm = decodeWavBufferToFloat32(ambBuf).pcm;
			}

			const mixed = mixTracksOffline(clips, {
				totalDurationMs: current.video.durationMs,
				sampleRate: 48000,
				originalPcm: pcm48k,
				originalVolume: current.audioMix.originalVolume,
				ambientPcm,
				keepAmbientBGM: current.audioMix.keepAmbientBGM,
			});
			await opfs.writeBlob(ProjectPaths.mixedTrack(current.id, lang), mixed.wavBlob);
			plan.stage = "mixed";
			await saveProject(current);
		}

		current.stage = "mixed";
		await saveProject(current);
		onProgress({ stage: "mixed", percent: 100, message: "配音、对齐与混音完成，已就绪可零等待预览！" });
		return current;
	}

	private async consumeJobSSE(
		jobId: string,
		headers: Record<string, string>,
		onItem: (index: number, audioUrl: string) => Promise<void>,
		signal: AbortSignal,
	): Promise<void> {
		const res = await fetch(`/v1/jobs/${jobId}/events`, { headers, signal });
		if (!res.ok || !res.body) {
			throw new Error(`SSE stream failed for job ${jobId}`);
		}
		const reader = res.body.getReader();
		const decoder = new TextDecoder();
		let buffer = "";
		const downloads: Promise<void>[] = [];

		while (true) {
			const { value, done } = await reader.read();
			if (done) break;
			buffer += decoder.decode(value, { stream: true });
			const frames = buffer.split("\n\n");
			buffer = frames.pop() ?? "";
			for (const frame of frames) {
				let eventName = "message";
				let dataLine = "";
				for (const line of frame.split("\n")) {
					if (line.startsWith("event:")) eventName = line.slice(6).trim();
					if (line.startsWith("data:")) dataLine += line.slice(5).trim();
				}
				if (!dataLine) continue;
				if (eventName === "item") {
					const payload = JSON.parse(dataLine) as { index: number; status: string; audio_url?: string };
					if (payload.status === "succeeded" && payload.audio_url) {
						downloads.push(onItem(payload.index, payload.audio_url));
					}
				} else if (eventName === "done") {
					await Promise.all(downloads);
					return;
				}
			}
		}
		await Promise.all(downloads);
	}
}
