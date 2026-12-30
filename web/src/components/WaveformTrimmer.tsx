import { Play, Sparkles, Square } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import {
	computeWaveformPeaks,
	type ReferenceCandidate,
} from "@/core/audio/referencePicker";
import { formatDuration } from "@/design-system/tokens";

interface WaveformTrimmerProps {
	pcm: Float32Array | null;
	sampleRate?: number;
	durationMs: number;
	startMs: number;
	endMs: number;
	transcript: string;
	candidates: ReferenceCandidate[];
	onChange: (next: { startMs: number; endMs: number; transcript: string }) => void;
}

export function WaveformTrimmer({
	pcm,
	sampleRate = 48000,
	durationMs,
	startMs,
	endMs,
	transcript,
	candidates,
	onChange,
}: WaveformTrimmerProps) {
	const canvasRef = useRef<HTMLCanvasElement | null>(null);
	const [playing, setPlaying] = useState(false);
	const audioCtxRef = useRef<AudioContext | null>(null);

	const peaks = useMemo(
		() => (pcm ? computeWaveformPeaks(pcm, 140) : new Float32Array(140).fill(0.25)),
		[pcm],
	);

	useEffect(() => {
		const canvas = canvasRef.current;
		if (!canvas) return;
		const ctx = canvas.getContext("2d");
		if (!ctx) return;

		const dpr = window.devicePixelRatio || 1;
		const width = canvas.clientWidth || 560;
		const height = 84;
		canvas.width = width * dpr;
		canvas.height = height * dpr;
		ctx.scale(dpr, dpr);

		ctx.clearRect(0, 0, width, height);
		const safeDur = Math.max(1000, durationMs);
		const selStartX = (startMs / safeDur) * width;
		const selEndX = (endMs / safeDur) * width;

		// Selection highlight band
		ctx.fillStyle = "rgba(56, 189, 248, 0.16)";
		ctx.fillRect(selStartX, 0, Math.max(4, selEndX - selStartX), height);

		const barW = width / peaks.length;
		for (let i = 0; i < peaks.length; i++) {
			const x = i * barW;
			const amp = Math.max(0.08, peaks[i] ?? 0.1);
			const h = amp * (height - 16);
			const y = (height - h) / 2;
			const inside = x >= selStartX && x <= selEndX;
			ctx.fillStyle = inside ? "#38bdf8" : "rgba(148, 163, 184, 0.35)";
			ctx.fillRect(x + 1, y, Math.max(1.5, barW - 2), h);
		}

		// Start & End handles
		ctx.fillStyle = "#38bdf8";
		ctx.fillRect(selStartX, 0, 2, height);
		ctx.fillRect(selEndX - 2, 0, 2, height);
	}, [peaks, startMs, endMs, durationMs]);

	const toggleAudition = () => {
		if (playing) {
			void audioCtxRef.current?.close();
			audioCtxRef.current = null;
			setPlaying(false);
			return;
		}
		if (!pcm || pcm.length === 0) return;
		const ctx = new AudioContext({ sampleRate });
		audioCtxRef.current = ctx;
		const sIdx = Math.max(0, Math.floor((startMs / 1000) * sampleRate));
		const eIdx = Math.min(pcm.length, Math.ceil((endMs / 1000) * sampleRate));
		const len = Math.max(1, eIdx - sIdx);
		const buf = ctx.createBuffer(1, len, sampleRate);
		buf.getChannelData(0).set(pcm.subarray(sIdx, eIdx));
		const src = ctx.createBufferSource();
		src.buffer = buf;
		src.connect(ctx.destination);
		src.onended = () => {
			setPlaying(false);
			void ctx.close();
		};
		setPlaying(true);
		src.start();
	};

	const safeDur = Math.max(3000, durationMs);

	return (
		<div className="space-y-3 rounded-xl border border-white/10 bg-white/[0.03] p-4">
			<div className="flex flex-wrap items-center justify-between gap-2">
				<div className="flex items-center gap-2 text-xs text-slate-300">
					<Sparkles className="h-3.5 w-3.5 text-sky-400" />
					<span>智能 VAD / SNR 参考音片段 (3–10s)</span>
					<span className="rounded bg-sky-500/15 px-1.5 py-0.5 text-sky-300 tabular-nums">
						{formatDuration(startMs)} → {formatDuration(endMs)} ({((endMs - startMs) / 1000).toFixed(1)}s)
					</span>
				</div>
				<button
					type="button"
					onClick={toggleAudition}
					className="inline-flex items-center gap-1.5 rounded-lg bg-sky-500/20 px-3 py-1 text-xs font-medium text-sky-200 hover:bg-sky-500/30 transition"
				>
					{playing ? <Square className="h-3 w-3" /> : <Play className="h-3 w-3" />}
					{playing ? "停止试听" : "本地试听"}
				</button>
			</div>

			{candidates.length > 0 && (
				<div className="flex flex-wrap gap-2">
					{candidates.map((cand, idx) => {
						const active = Math.abs(cand.startMs - startMs) < 100 && Math.abs(cand.endMs - endMs) < 100;
						return (
							<button
								key={`${cand.startMs}-${cand.endMs}`}
								type="button"
								onClick={() => onChange({ startMs: cand.startMs, endMs: cand.endMs, transcript })}
								className={`rounded-lg border px-2.5 py-1 text-xs transition tabular-nums ${
									active
										? "border-sky-400 bg-sky-500/20 text-sky-200"
										: "border-white/10 bg-white/5 text-slate-300 hover:border-white/25"
								}`}
							>
								推荐 #{idx + 1} · {formatDuration(cand.startMs)}–{formatDuration(cand.endMs)} · SNR {cand.snrDb}dB
							</button>
						);
					})}
				</div>
			)}

			<canvas
				ref={canvasRef}
				className="h-[84px] w-full rounded-lg bg-slate-950/60 cursor-pointer"
				onClick={(e) => {
					const rect = e.currentTarget.getBoundingClientRect();
					const ratio = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width));
					const clickedMs = Math.round(ratio * safeDur);
					const span = Math.max(3000, Math.min(10000, endMs - startMs || 6000));
					const nextStart = Math.max(0, Math.min(safeDur - span, clickedMs - span / 2));
					onChange({ startMs: Math.round(nextStart), endMs: Math.round(nextStart + span), transcript });
				}}
			/>

			<div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
				<label className="text-xs text-slate-400">
					起点: <span className="tabular-nums text-slate-200">{(startMs / 1000).toFixed(1)}s</span>
					<input
						type="range"
						min={0}
						max={Math.max(0, safeDur - 3000)}
						step={100}
						value={startMs}
						onChange={(e) => {
							const s = Number(e.target.value);
							const nextEnd = Math.min(safeDur, Math.max(s + 3000, Math.min(s + 10000, endMs)));
							onChange({ startMs: s, endMs: nextEnd, transcript });
						}}
						className="mt-1 w-full accent-sky-400"
					/>
				</label>
				<label className="text-xs text-slate-400">
					终点: <span className="tabular-nums text-slate-200">{(endMs / 1000).toFixed(1)}s</span>
					<input
						type="range"
						min={Math.min(safeDur, startMs + 3000)}
						max={Math.min(safeDur, startMs + 10000)}
						step={100}
						value={endMs}
						onChange={(e) => onChange({ startMs, endMs: Number(e.target.value), transcript })}
						className="mt-1 w-full accent-sky-400"
					/>
				</label>
			</div>

			<div>
				<label className="block text-xs text-slate-400 mb-1">
					参考音频文本（可选，填写可进一步提升声音克隆相似度）
				</label>
				<input
					type="text"
					value={transcript}
					onChange={(e) => onChange({ startMs, endMs, transcript: e.target.value })}
					placeholder="输入该片段对应的原话..."
					className="w-full rounded-lg border border-white/10 bg-slate-950/60 px-3 py-1.5 text-sm text-white placeholder:text-slate-500 focus:border-sky-400 focus:outline-none"
				/>
			</div>
		</div>
	);
}
