import { Download, RefreshCw } from "lucide-react";
import type { SubtitleCue } from "@/core/storage/db";
import { formatSRTTimestamp, serializeSRT } from "@/core/subtitles/srtCodec";

interface SubtitleEditorProps {
	sourceCues: SubtitleCue[];
	targetCues: SubtitleCue[];
	targetLang: string;
	currentTimeMs?: number;
	onSeek?: (ms: number) => void;
	onEditTargetCue: (index: number, nextText: string) => void;
	onChangeSpeaker?: (index: number, speakerId: string) => void;
	onRedubCue?: (index: number) => Promise<void>;
	redubbingIndex?: number | null;
}

export function SubtitleEditor({
	sourceCues,
	targetCues,
	targetLang,
	currentTimeMs = 0,
	onSeek,
	onEditTargetCue,
	onChangeSpeaker,
	onRedubCue,
	redubbingIndex,
}: SubtitleEditorProps) {
	const downloadSRT = (cues: SubtitleCue[], suffix: string) => {
		const content = serializeSRT(cues);
		const blob = new Blob([content], { type: "text/plain;charset=utf-8" });
		const url = URL.createObjectURL(blob);
		const a = document.createElement("a");
		a.href = url;
		a.download = `subtitles-${suffix}.srt`;
		a.click();
		URL.revokeObjectURL(url);
	};

	return (
		<div className="space-y-3">
			<div className="flex items-center justify-between">
				<h3 className="text-sm font-medium text-slate-200">
					双语字幕与单句微调 ({targetCues.length} 句)
				</h3>
				<div className="flex gap-2">
					<button
						type="button"
						onClick={() => downloadSRT(sourceCues, "source")}
						className="inline-flex items-center gap-1 rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-xs text-slate-300 hover:bg-white/10"
					>
						<Download className="h-3.5 w-3.5" /> 原文 SRT
					</button>
					<button
						type="button"
						onClick={() => downloadSRT(targetCues, targetLang)}
						className="inline-flex items-center gap-1 rounded-lg border border-sky-400/30 bg-sky-500/15 px-2.5 py-1 text-xs text-sky-200 hover:bg-sky-500/25"
					>
						<Download className="h-3.5 w-3.5" /> 译文 SRT ({targetLang.toUpperCase()})
					</button>
				</div>
			</div>

			<div className="max-h-[340px] space-y-2 overflow-y-auto pr-1">
				{targetCues.map((cue, idx) => {
					const src = sourceCues[idx];
					const isActive = currentTimeMs >= cue.startMs && currentTimeMs <= cue.endMs;
					return (
						<div
							key={cue.index}
							className={`rounded-xl border p-3 transition ${
								isActive
									? "border-sky-400/60 bg-sky-500/10"
									: "border-white/10 bg-white/[0.02] hover:border-white/20"
							}`}
						>
							<div className="mb-1.5 flex flex-wrap items-center justify-between gap-2 text-[11px] text-slate-400 tabular-nums">
								<button
									type="button"
									onClick={() => onSeek?.(cue.startMs)}
									className="hover:text-sky-300 transition"
								>
									#{idx + 1} · {formatSRTTimestamp(cue.startMs)} → {formatSRTTimestamp(cue.endMs)}
								</button>
								<div className="flex items-center gap-2">
									{onChangeSpeaker && (
										<select
											value={cue.speakerId ?? "S1"}
											onChange={(e) => onChangeSpeaker(idx, e.target.value)}
											className="rounded bg-slate-900 border border-white/10 px-1.5 py-0.5 text-[11px] text-slate-200"
										>
											{["S1", "S2", "S3", "S4"].map((sp) => (
												<option key={sp} value={sp}>
													{sp}
												</option>
											))}
										</select>
									)}
									{onRedubCue && (
										<button
											type="button"
											disabled={redubbingIndex === idx}
											onClick={() => void onRedubCue(idx)}
											className="inline-flex items-center gap-1 rounded bg-indigo-500/20 px-2 py-0.5 text-[11px] text-indigo-200 hover:bg-indigo-500/30 disabled:opacity-50"
										>
											<RefreshCw
												className={`h-3 w-3 ${redubbingIndex === idx ? "animate-spin" : ""}`}
											/>
											单句重配
										</button>
									)}
								</div>
							</div>
							{src && <p className="mb-1 text-xs text-slate-400">{src.text}</p>}
							<input
								type="text"
								value={cue.text}
								onChange={(e) => onEditTargetCue(idx, e.target.value)}
								className="w-full rounded-lg border border-white/10 bg-slate-950/60 px-2.5 py-1.5 text-sm text-white focus:border-sky-400 focus:outline-none"
							/>
						</div>
					);
				})}
			</div>
		</div>
	);
}
