import {
	ArrowLeft,
	Download,
	Headphones,
	Pause,
	Play,
	ShieldAlert,
	Sparkles,
	Volume2,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { authHeaders } from "@/api/client";
import {
	exportTranslatedVideo,
	saveBlobToDisk,
	type ExportProgress,
	type ExportResult,
} from "@/core/media/exporter";
import { opfs, ProjectPaths, type ProjectManifest } from "@/core/storage";
import { LiquidGlassCard } from "@/design-system/LiquidGlassCard";
import { formatDuration, VIDEO_FILTERS } from "@/design-system/tokens";
import { useStudioStore } from "@/store/useStudioStore";
import { SubtitleEditor } from "./SubtitleEditor";

interface PreviewPlayerProps {
	project: ProjectManifest;
}

export function PreviewPlayer({ project }: PreviewPlayerProps) {
	const { t } = useTranslation();
	const { setView, updateActiveProject } = useStudioStore();
	const [selectedLang, setSelectedLang] = useState(project.targetLangs[0] ?? "en");
	const [videoUrl, setVideoUrl] = useState<string | null>(null);
	const [dubAudioUrl, setDubAudioUrl] = useState<string | null>(null);
	const [playing, setPlaying] = useState(false);
	const [currentMs, setCurrentMs] = useState(0);
	const [holdingOriginal, setHoldingOriginal] = useState(false);
	const [exporting, setExporting] = useState<ExportProgress | null>(null);
	const [lastExport, setLastExport] = useState<ExportResult | null>(null);
	const [redubbingIdx, setRedubbingIdx] = useState<number | null>(null);

	const videoRef = useRef<HTMLVideoElement | null>(null);
	const audioRef = useRef<HTMLAudioElement | null>(null);

	useEffect(() => {
		let revokedV: string | null = null;
		void (async () => {
			try {
				const blob = await opfs.readBlob(
					ProjectPaths.sourceVideo(project.id, project.video.ext),
					"video/mp4",
				);
				revokedV = URL.createObjectURL(blob);
				setVideoUrl(revokedV);
			} catch {
				// Ignore
			}
		})();
		return () => {
			if (revokedV) URL.revokeObjectURL(revokedV);
		};
	}, [project.id, project.video.ext]);

	useEffect(() => {
		let revokedA: string | null = null;
		void (async () => {
			try {
				const path = ProjectPaths.mixedTrack(project.id, selectedLang);
				if (await opfs.exists(path)) {
					const blob = await opfs.readBlob(path, "audio/wav");
					revokedA = URL.createObjectURL(blob);
					setDubAudioUrl(revokedA);
				}
			} catch {
				setDubAudioUrl(null);
			}
		})();
		return () => {
			if (revokedA) URL.revokeObjectURL(revokedA);
		};
	}, [project.id, selectedLang]);

	// Keep muted <video> and dubbed <audio> clock-synced
	const togglePlay = async () => {
		const v = videoRef.current;
		const a = audioRef.current;
		if (!v) return;
		if (playing) {
			v.pause();
			a?.pause();
			setPlaying(false);
		} else {
			if (a) a.currentTime = v.currentTime;
			await v.play().catch(() => {});
			await a?.play().catch(() => {});
			setPlaying(true);
		}
	};

	const seekTo = (ms: number) => {
		const sec = ms / 1000;
		if (videoRef.current) videoRef.current.currentTime = sec;
		if (audioRef.current) audioRef.current.currentTime = sec;
		setCurrentMs(ms);
	};

	const plan = project.plans[selectedLang];
	const targetCues = plan?.translatedCues ?? [];
	const activeSrcCue = project.sourceCues.find(
		(c) => currentMs >= c.startMs && currentMs <= c.endMs,
	);
	const activeDstCue = targetCues.find((c) => currentMs >= c.startMs && currentMs <= c.endMs);
	const activeFilter = VIDEO_FILTERS.find((f) => f.id === project.filter.style) ?? VIDEO_FILTERS[0];

	const handleExport = async () => {
		setExporting({ phase: "fast-mux", percent: 5, message: "准备导出..." });
		try {
			const res = await exportTranslatedVideo(project, selectedLang, setExporting);
			setLastExport(res);
			await saveBlobToDisk(res.blob, res.fileName);
		} finally {
			setExporting(null);
		}
	};

	const handleRedubSingleCue = async (idx: number) => {
		const cue = targetCues[idx];
		if (!cue) return;
		setRedubbingIdx(idx);
		try {
			const headers = await authHeaders();
			const useClone = plan?.voiceMode === "clone" && Boolean(project.references[0]?.uploadedVoiceId);
			const res = await fetch("/v1/jobs", {
				method: "POST",
				headers: { ...headers, "Content-Type": "application/json" },
				body: JSON.stringify({
					voice_type: useClone ? "clone" : "preset",
					voice_id: useClone ? project.references[0]?.uploadedVoiceId : undefined,
					preset_voice_id: !useClone ? plan?.presetVoiceId ?? "preset_en_female_clear" : undefined,
					language: selectedLang,
					format: "wav",
					texts: [cue.text],
				}),
			});
			if (res.ok) {
				const { job_id: jobId } = (await res.json()) as { job_id: string };
				for (let i = 0; i < 40; i++) {
					const poll = await fetch(`/v1/jobs/${jobId}`, { headers });
					const data = (await poll.json()) as {
						status: string;
						items?: Array<{ audio_url?: string }>;
					};
					const url = data.items?.[0]?.audio_url;
					if (url) {
						const audioRes = await fetch(url, { headers });
						if (audioRes.ok) {
							await opfs.writeBlob(
								ProjectPaths.ttsCue(project.id, selectedLang, idx, "wav"),
								await audioRes.arrayBuffer(),
							);
						}
						break;
					}
					await new Promise((r) => setTimeout(r, 200));
				}
			}
		} finally {
			setRedubbingIdx(null);
		}
	};

	return (
		<div className="mx-auto max-w-6xl space-y-6 px-6 py-6">
			{/* Top Action Header */}
			<div className="flex flex-wrap items-center justify-between gap-4">
				<div className="flex items-center gap-3">
					<button
						type="button"
						onClick={() => setView("home")}
						className="inline-flex items-center gap-1.5 rounded-xl border border-white/10 bg-white/5 px-3 py-1.5 text-xs text-slate-300 hover:bg-white/10"
					>
						<ArrowLeft className="h-3.5 w-3.5" /> {t("backHome")}
					</button>
					<h1 className="text-base font-semibold text-white">{project.title}</h1>
				</div>

				<div className="flex flex-wrap items-center gap-2">
					{/* Multi-language track switcher */}
					<div className="flex rounded-xl border border-white/10 bg-white/5 p-1 text-xs">
						{project.targetLangs.map((lang) => (
							<button
								key={lang}
								type="button"
								onClick={() => setSelectedLang(lang)}
								className={`rounded-lg px-3 py-1 font-medium uppercase transition ${
									selectedLang === lang ? "bg-sky-500/30 text-white" : "text-slate-400 hover:text-white"
								}`}
							>
								{lang}
							</button>
						))}
					</div>

					<button
						type="button"
						disabled={Boolean(exporting)}
						onClick={() => void handleExport()}
						className="inline-flex items-center gap-2 rounded-xl bg-gradient-to-r from-emerald-500 to-sky-500 px-5 py-2 text-xs font-semibold text-white shadow-lg shadow-sky-500/20 hover:brightness-110 disabled:opacity-50 transition"
					>
						<Download className="h-4 w-4" />
						{exporting ? `${exporting.message} (${exporting.percent}%)` : t("exportVideo")}
					</button>
				</div>
			</div>

			{/* Main Two-Column Preview + Subtitle Editor */}
			<div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
				<div className="lg:col-span-7 space-y-4">
					<LiquidGlassCard ambientColor={project.video.ambientColor} className="overflow-hidden">
						<div className="relative aspect-video w-full bg-black">
							{videoUrl ? (
								<video
									ref={videoRef}
									src={videoUrl}
									muted={!holdingOriginal}
									playsInline
									onTimeUpdate={(e) => setCurrentMs(Math.round(e.currentTarget.currentTime * 1000))}
									onEnded={() => setPlaying(false)}
									className="h-full w-full object-contain"
									style={{ filter: activeFilter?.cssFilter ?? "none" }}
								/>
							) : (
								<div className="flex h-full items-center justify-center text-sm text-slate-500">
									正在加载本地 OPFS 视频...
								</div>
							)}
							{dubAudioUrl && (
								<audio ref={audioRef} src={dubAudioUrl} muted={holdingOriginal} className="hidden" />
							)}

							{/* Live Bilingual Frosted-Glass Subtitle Overlay */}
							{(activeSrcCue || activeDstCue) && (
								<div className="pointer-events-none absolute inset-x-6 bottom-5 flex justify-center text-center">
									<div
										className={`rounded-2xl px-4 py-2 ${
											project.subtitleStyle.frostedGlass ? "backdrop-blur-md border border-white/15" : ""
										}`}
										style={{ backgroundColor: project.subtitleStyle.backgroundColor }}
									>
										{project.subtitleStyle.showSource && activeSrcCue && (
											<div className="text-xs text-slate-200/90">{activeSrcCue.text}</div>
										)}
										{project.subtitleStyle.showTarget && activeDstCue && (
											<div
												className="font-semibold"
												style={{ color: project.subtitleStyle.textColor }}
											>
												{activeDstCue.text}
											</div>
										)}
									</div>
								</div>
							)}
						</div>

						{/* Playback Controls */}
						<div className="flex items-center gap-3 border-t border-white/10 p-3.5">
							<button
								type="button"
								onClick={() => void togglePlay()}
								className="flex h-9 w-9 items-center justify-center rounded-full bg-sky-500/25 text-sky-200 hover:bg-sky-500/40 transition"
							>
								{playing ? <Pause className="h-4 w-4" /> : <Play className="h-4 w-4" />}
							</button>
							<span className="text-xs text-slate-300 tabular-nums">
								{formatDuration(currentMs)} / {formatDuration(project.video.durationMs)}
							</span>
							<input
								type="range"
								min={0}
								max={Math.max(1000, project.video.durationMs)}
								value={currentMs}
								onChange={(e) => seekTo(Number(e.target.value))}
								className="flex-1 accent-sky-400"
							/>
							<button
								type="button"
								onPointerDown={() => setHoldingOriginal(true)}
								onPointerUp={() => setHoldingOriginal(false)}
								onPointerLeave={() => setHoldingOriginal(false)}
								className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs transition select-none ${
									holdingOriginal
										? "bg-amber-500/30 text-amber-200 ring-1 ring-amber-400/50"
										: "bg-white/5 text-slate-300 hover:bg-white/10"
								}`}
							>
								{holdingOriginal ? <Volume2 className="h-3.5 w-3.5" /> : <Headphones className="h-3.5 w-3.5" />}
								{holdingOriginal ? "正在听原声" : "长按听原声"}
							</button>
						</div>
					</LiquidGlassCard>

					{/* AI Disclosure & Export Summary */}
					{(plan?.usedVoiceClone || lastExport) && (
						<LiquidGlassCard className="p-4 flex flex-wrap items-center justify-between gap-3 text-xs">
							<div className="flex items-center gap-2 text-slate-300">
								<ShieldAlert className="h-4 w-4 text-sky-400 shrink-0" />
								<span>{t("aiNotice")}</span>
							</div>
							{lastExport && (
								<span className="inline-flex items-center gap-1 rounded-lg bg-emerald-500/15 px-2.5 py-1 text-emerald-300 tabular-nums">
									<Sparkles className="h-3.5 w-3.5" />
									已导出 {lastExport.fileName} ({lastExport.engine}, {lastExport.elapsedMs}ms)
								</span>
							)}
						</LiquidGlassCard>
					)}
				</div>

				{/* Right Column: Live Subtitle Editor + Single-Cue Redub */}
				<div className="lg:col-span-5">
					<LiquidGlassCard className="p-5">
						<SubtitleEditor
							sourceCues={project.sourceCues}
							targetCues={targetCues}
							targetLang={selectedLang}
							currentTimeMs={currentMs}
							onSeek={seekTo}
							redubbingIndex={redubbingIdx}
							onRedubCue={handleRedubSingleCue}
							onEditTargetCue={(idx, nextText) => {
								void updateActiveProject((p) => {
									const curPlan = p.plans[selectedLang];
									if (!curPlan) return p;
									const nextCues = curPlan.translatedCues.map((c, i) =>
										i === idx ? { ...c, text: nextText } : c,
									);
									return {
										...p,
										plans: { ...p.plans, [selectedLang]: { ...curPlan, translatedCues: nextCues } },
									};
								});
							}}
							onChangeSpeaker={(idx, speakerId) => {
								void updateActiveProject((p) => {
									const curPlan = p.plans[selectedLang];
									if (!curPlan) return p;
									const nextCues = curPlan.translatedCues.map((c, i) =>
										i === idx ? { ...c, speakerId } : c,
									);
									return {
										...p,
										plans: { ...p.plans, [selectedLang]: { ...curPlan, translatedCues: nextCues } },
									};
								});
							}}
						/>
					</LiquidGlassCard>
				</div>
			</div>
		</div>
	);
}
