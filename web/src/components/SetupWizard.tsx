import { AnimatePresence, motion } from "motion/react";
import {
	ArrowLeft,
	ArrowRight,
	CheckCircle2,
	Cpu,
	Eye,
	HardDrive,
	Mic,
	Rocket,
	ShieldCheck,
	Sliders,
	Sparkles,
	Subtitles,
	Users,
	Wand2,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { apiClient, authHeaders } from "@/api/client";
import { checkStorageQuota, type ProjectManifest, type StorageQuotaReport } from "@/core/storage";
import { LiquidGlassCard } from "@/design-system/LiquidGlassCard";
import {
	FILTER_SCOPES,
	formatBytes,
	formatDuration,
	SOURCE_LANGUAGES,
	SPRING_PHYSICS,
	TARGET_LANGUAGES,
	VIDEO_FILTERS,
	WIZARD_STEPS,
} from "@/design-system/tokens";
import { useStudioStore } from "@/store/useStudioStore";
import { WaveformTrimmer } from "./WaveformTrimmer";

interface PresetVoiceItem {
	preset_voice_id?: string;
	name?: string;
	language?: string;
	description?: string;
}

interface SetupWizardProps {
	project: ProjectManifest;
	onLaunchPipeline: () => void;
}

export function SetupWizard({ project, onLaunchPipeline }: SetupWizardProps) {
	const { t } = useTranslation();
	const { activePcm48k, referenceCandidates, updateActiveProject, setView } = useStudioStore();
	const [step, setStep] = useState(project.wizardStep || 1);
	const [direction, setDirection] = useState(1);
	const [comparingOriginal, setComparingOriginal] = useState(false);
	const [presetVoices, setPresetVoices] = useState<PresetVoiceItem[]>([]);
	const [quota, setQuota] = useState<StorageQuotaReport | null>(null);

	useEffect(() => {
		void checkStorageQuota(project.video.fileSizeBytes).then(setQuota);
		void (async () => {
			try {
				const headers = await authHeaders();
				const { data } = await apiClient.GET("/v1/preset-voices", { headers });
				if (data?.items) setPresetVoices(data.items);
			} catch {
				// Offline fallback presets
			}
		})();
	}, [project.video.fileSizeBytes]);

	const goStep = (next: number) => {
		const clamped = Math.max(1, Math.min(8, next));
		setDirection(clamped >= step ? 1 : -1);
		setStep(clamped);
		void updateActiveProject((p) => ({ ...p, wizardStep: clamped }));
	};

	const activeFilter = VIDEO_FILTERS.find((f) => f.id === project.filter.style) ?? VIDEO_FILTERS[0];
	const primaryRef = project.references[0] ?? {
		speakerId: "S1",
		startMs: 0,
		endMs: Math.min(6000, project.video.durationMs),
		transcript: "",
	};

	const hasWebCodecs = typeof VideoDecoder !== "undefined" && typeof VideoEncoder !== "undefined";
	const hasWebGPU = typeof navigator !== "undefined" && "gpu" in navigator;
	const hasSAB = typeof SharedArrayBuffer !== "undefined";

	return (
		<div className="mx-auto max-w-5xl space-y-6 px-6 py-6">
			{/* Top Bar & 8-Step Liquid Glass Pill Indicator */}
			<div className="flex flex-wrap items-center justify-between gap-4">
				<button
					type="button"
					onClick={() => setView("home")}
					className="inline-flex items-center gap-1.5 rounded-xl border border-white/10 bg-white/5 px-3 py-1.5 text-xs text-slate-300 hover:bg-white/10 transition"
				>
					<ArrowLeft className="h-3.5 w-3.5" /> {t("backHome")}
				</button>
				<div className="text-xs text-slate-400">
					{project.video.fileName} · {formatDuration(project.video.durationMs)} ·{" "}
					{project.video.width}×{project.video.height}
				</div>
			</div>

			<div className="liquid-glass flex items-center gap-1 overflow-x-auto rounded-2xl p-1.5">
				{WIZARD_STEPS.map((item) => {
					const active = step === item.step;
					return (
						<button
							key={item.step}
							type="button"
							onClick={() => goStep(item.step)}
							className={`relative flex-1 whitespace-nowrap rounded-xl px-3 py-2 text-xs font-medium transition ${
								active ? "text-white" : "text-slate-400 hover:text-slate-200"
							}`}
						>
							{active && (
								<motion.div
									layoutId="wizard-active-pill"
									transition={SPRING_PHYSICS}
									className="absolute inset-0 rounded-xl bg-gradient-to-r from-sky-500/35 to-indigo-500/35 ring-1 ring-sky-400/40"
								/>
							)}
							<span className="relative z-10">
								{item.step}. {item.title}
							</span>
						</button>
					);
				})}
			</div>

			{/* Step Body with Direction-Aware Spring Transition */}
			<LiquidGlassCard ambientColor={project.video.ambientColor} className="min-h-[420px] p-6">
				<AnimatePresence mode="wait" custom={direction}>
					<motion.div
						key={step}
						initial={{ opacity: 0, x: direction * 24 }}
						animate={{ opacity: 1, x: 0 }}
						exit={{ opacity: 0, x: -direction * 24 }}
						transition={SPRING_PHYSICS}
						className="space-y-6"
					>
						{/* Step 1: Source Language */}
						{step === 1 && (
							<div className="space-y-4">
								<div className="flex items-center justify-between">
									<div>
										<h2 className="text-lg font-semibold">Step 1 · 选择视频原语言</h2>
										<p className="text-xs text-slate-400 mt-1">
											支持 19 种源语言或交由 ASR 自动探测语种
										</p>
									</div>
									{project.detectedSourceLang && (
										<span className="rounded-full bg-emerald-500/20 px-3 py-1 text-xs text-emerald-300">
											已探测: {project.detectedSourceLang.toUpperCase()}
										</span>
									)}
								</div>
								<div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4 md:grid-cols-5">
									{SOURCE_LANGUAGES.map((lang) => {
										const selected = project.sourceLang === lang.code;
										return (
											<button
												key={lang.code}
												type="button"
												onClick={() =>
													void updateActiveProject((p) => ({
														...p,
														sourceLang: lang.code,
														targetLangs: p.targetLangs.filter((tl) => tl !== lang.code),
													}))
												}
												className={`rounded-xl border p-3 text-left transition ${
													selected
														? "border-sky-400 bg-sky-500/20 text-white"
														: "border-white/10 bg-white/[0.03] text-slate-300 hover:border-white/25"
												}`}
											>
												<div className="text-sm font-medium">{lang.nativeLabel}</div>
												<div className="text-[11px] text-slate-400">{lang.label}</div>
											</button>
										);
									})}
								</div>
							</div>
						)}

						{/* Step 2: Translation Mode */}
						{step === 2 && (
							<div className="space-y-5">
								<div>
									<h2 className="text-lg font-semibold">Step 2 · 翻译方式与源字幕规整</h2>
									<p className="text-xs text-slate-400 mt-1">
										多目标语言共享一次源字幕语法规整，节省算力且翻译更连贯
									</p>
								</div>
								<div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
									{(
										[
											{
												id: "llm",
												title: "LLM 上下文精译（推荐）",
												desc: "结合前后句语境与口语风格，自动控制译文长度适配配音节奏",
											},
											{
												id: "fast",
												title: "极速直译模式",
												desc: "低延迟高吞吐批量直译，适合快速预览与多语言批量出片",
											},
										] as const
									).map((opt) => (
										<button
											key={opt.id}
											type="button"
											onClick={() =>
												void updateActiveProject((p) => ({ ...p, translationMode: opt.id }))
											}
											className={`rounded-2xl border p-5 text-left transition ${
												project.translationMode === opt.id
													? "border-sky-400 bg-sky-500/15"
													: "border-white/10 bg-white/[0.03] hover:border-white/25"
											}`}
										>
											<div className="flex items-center gap-2 text-sm font-semibold text-white">
												<Sparkles className="h-4 w-4 text-sky-400" />
												{opt.title}
											</div>
											<p className="mt-2 text-xs text-slate-400 leading-relaxed">{opt.desc}</p>
										</button>
									))}
								</div>
								<label className="flex items-center justify-between rounded-2xl border border-white/10 bg-white/[0.03] p-4 cursor-pointer">
									<div>
										<div className="text-sm font-medium text-white">一键规整源字幕语法</div>
										<div className="text-xs text-slate-400">
											自动补全标点、去除“嗯/啊/um”等口癖，大幅提升翻译与配音质量
										</div>
									</div>
									<input
										type="checkbox"
										checked={project.normalizeSource}
										onChange={(e) =>
											void updateActiveProject((p) => ({
												...p,
												normalizeSource: e.target.checked,
											}))
										}
										className="h-5 w-5 accent-sky-400"
									/>
								</label>
							</div>
						)}

						{/* Step 3: Target Languages */}
						{step === 3 && (
							<div className="space-y-4">
								<div>
									<h2 className="text-lg font-semibold">Step 3 · 选择目标语言（支持多语种批量出片）</h2>
									<p className="text-xs text-slate-400 mt-1">
										已自动排除当前原语言，可同时勾选多个目标语言独立生成配音轨
									</p>
								</div>
								<div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
									{TARGET_LANGUAGES.filter((l) => l.code !== project.sourceLang).map((lang) => {
										const selected = project.targetLangs.includes(lang.code);
										return (
											<button
												key={lang.code}
												type="button"
												onClick={() =>
													void updateActiveProject((p) => {
														const exists = p.targetLangs.includes(lang.code);
														const next = exists
															? p.targetLangs.filter((c) => c !== lang.code)
															: [...p.targetLangs, lang.code];
														return { ...p, targetLangs: next.length > 0 ? next : [lang.code] };
													})
												}
												className={`rounded-xl border p-3 text-left transition ${
													selected
														? "border-sky-400 bg-sky-500/20 text-white"
														: "border-white/10 bg-white/[0.03] text-slate-300 hover:border-white/25"
												}`}
											>
												<div className="flex items-center justify-between">
													<span className="text-sm font-medium">{lang.nativeLabel}</span>
													{lang.supportsClone && (
														<span className="rounded bg-emerald-500/20 px-1.5 py-0.5 text-[10px] text-emerald-300">
															克隆
														</span>
													)}
												</div>
												<div className="text-[11px] text-slate-400">{lang.label}</div>
											</button>
										);
									})}
								</div>
							</div>
						)}

						{/* Step 4: Voice Clone / Preset & Waveform Trimmer */}
						{step === 4 && (
							<div className="space-y-5">
								<div className="flex flex-wrap items-center justify-between gap-3">
									<div>
										<h2 className="text-lg font-semibold flex items-center gap-2">
											<Mic className="h-5 w-5 text-sky-400" /> Step 4 · 配音音色与参考人声裁剪
										</h2>
										<p className="text-xs text-slate-400 mt-1">
											每种目标语言可独立选择「原声克隆」或「预设音色」
										</p>
									</div>
									<div className="flex items-center gap-2 text-xs">
										<Users className="h-4 w-4 text-slate-400" />
										<span className="text-slate-400">说话人数:</span>
										{(["auto", 1, 2, 3, 4] as const).map((cnt) => (
											<button
												key={String(cnt)}
												type="button"
												onClick={() =>
													void updateActiveProject((p) => ({ ...p, speakerCountMode: cnt }))
												}
												className={`rounded-lg px-2.5 py-1 transition ${
													project.speakerCountMode === cnt
														? "bg-sky-500/25 text-sky-200 ring-1 ring-sky-400/50"
														: "bg-white/5 text-slate-400 hover:text-white"
												}`}
											>
												{cnt === "auto" ? "自动" : `${cnt}人`}
											</button>
										))}
									</div>
								</div>

								{/* Per-target-language voice mode selector */}
								<div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
									{project.targetLangs.map((lang) => {
										const plan = project.plans[lang];
										const mode = plan?.voiceMode ?? "clone";
										const langPresets = presetVoices.filter((pv) => pv.language === lang);
										return (
											<div
												key={lang}
												className="rounded-xl border border-white/10 bg-white/[0.03] p-3.5 space-y-2.5"
											>
												<div className="flex items-center justify-between">
													<span className="text-sm font-medium uppercase text-sky-300">{lang}</span>
													<div className="flex rounded-lg bg-slate-950/60 p-0.5 text-xs">
														{(["clone", "preset"] as const).map((vm) => (
															<button
																key={vm}
																type="button"
																onClick={() =>
																	void updateActiveProject((p) => ({
																		...p,
																		plans: {
																			...p.plans,
																			[lang]: {
																				lang,
																				stage: p.plans[lang]?.stage ?? "configured",
																				voiceMode: vm,
																				presetVoiceId:
																					p.plans[lang]?.presetVoiceId ??
																					langPresets[0]?.preset_voice_id ??
																					"preset_en_female_clear",
																				completedCues: p.plans[lang]?.completedCues ?? 0,
																				totalCues: p.plans[lang]?.totalCues ?? 0,
																				emptyTranslations: 0,
																				stretchedCues: 0,
																				trimmedCues: 0,
																				translatedCues: p.plans[lang]?.translatedCues ?? [],
																				usedVoiceClone: vm === "clone",
																			},
																		},
																	}))
																}
																className={`rounded-md px-2.5 py-1 transition ${
																	mode === vm
																		? "bg-sky-500/30 text-white"
																		: "text-slate-400 hover:text-white"
																}`}
															>
																{vm === "clone" ? "原声克隆" : "预设音色"}
															</button>
														))}
													</div>
												</div>
												{mode === "preset" && (
													<select
														value={plan?.presetVoiceId ?? langPresets[0]?.preset_voice_id ?? "preset_en_female_clear"}
														onChange={(e) =>
															void updateActiveProject((p) => ({
																...p,
																plans: {
																	...p.plans,
																	[lang]: {
																		...(p.plans[lang] ?? {
																			lang,
																			stage: "configured",
																			voiceMode: "preset",
																			completedCues: 0,
																			totalCues: 0,
																			emptyTranslations: 0,
																			stretchedCues: 0,
																			trimmedCues: 0,
																			translatedCues: [],
																			usedVoiceClone: false,
																		}),
																		presetVoiceId: e.target.value,
																	},
																},
															}))
														}
														className="w-full rounded-lg border border-white/10 bg-slate-950/70 px-2.5 py-1.5 text-xs text-white"
													>
														{(langPresets.length > 0 ? langPresets : presetVoices).map((pv) => (
															<option key={pv.preset_voice_id} value={pv.preset_voice_id}>
																{pv.name} ({pv.language})
															</option>
														))}
													</select>
												)}
											</div>
										);
									})}
								</div>

								<WaveformTrimmer
									pcm={activePcm48k}
									durationMs={project.video.durationMs}
									startMs={primaryRef.startMs}
									endMs={primaryRef.endMs}
									transcript={primaryRef.transcript}
									candidates={referenceCandidates}
									onChange={(next) =>
										void updateActiveProject((p) => ({
											...p,
											references: [{ ...primaryRef, ...next }],
										}))
									}
								/>
							</div>
						)}

						{/* Step 5: Audio Mix */}
						{step === 5 && (
							<div className="space-y-5">
								<div>
									<h2 className="text-lg font-semibold flex items-center gap-2">
										<Sliders className="h-5 w-5 text-sky-400" /> Step 5 · 音频混合与背景环境音
									</h2>
									<p className="text-xs text-slate-400 mt-1">
										浏览器端 OfflineAudioContext 48kHz 离线混音 + 软限幅防爆音
									</p>
								</div>
								<div className="rounded-2xl border border-white/10 bg-white/[0.03] p-5 space-y-3">
									<div className="flex items-center justify-between text-sm">
										<span>保留原声音量</span>
										<span className="font-semibold text-sky-300 tabular-nums">
											{Math.round(project.audioMix.originalVolume * 100)}%
										</span>
									</div>
									<input
										type="range"
										min={0}
										max={100}
										value={Math.round(project.audioMix.originalVolume * 100)}
										onChange={(e) => {
											const vol = Number(e.target.value) / 100;
											void updateActiveProject((p) => ({
												...p,
												audioMix: {
													originalVolume: vol,
													keepAmbientBGM: vol > 0.05 ? false : p.audioMix.keepAmbientBGM,
												},
											}));
										}}
										className="w-full accent-sky-400"
									/>
									<p className="text-xs text-slate-400">
										推荐 0%–15%。若保留原声音量 &gt; 5%，将自动关闭环境音分离以避免重复叠加。
									</p>
								</div>
								<label className="flex items-center justify-between rounded-2xl border border-white/10 bg-white/[0.03] p-5 cursor-pointer">
									<div>
										<div className="text-sm font-medium text-white">AI 分离并保留背景环境音 / BGM</div>
										<div className="text-xs text-slate-400 mt-0.5">
											剥离原人声，仅保留背景音乐与环境声（突破硬件限制，所有设备可用）
										</div>
									</div>
									<input
										type="checkbox"
										checked={project.audioMix.keepAmbientBGM}
										onChange={(e) => {
											const keep = e.target.checked;
											void updateActiveProject((p) => ({
												...p,
												audioMix: {
													keepAmbientBGM: keep,
													originalVolume: keep ? 0 : p.audioMix.originalVolume,
												},
											}));
										}}
										className="h-5 w-5 accent-sky-400"
									/>
								</label>
							</div>
						)}

						{/* Step 6: Subtitle Style + Live WYSIWYG Preview */}
						{step === 6 && (
							<div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
								<div className="space-y-4">
									<h2 className="text-lg font-semibold flex items-center gap-2">
										<Subtitles className="h-5 w-5 text-sky-400" /> Step 6 · 双语字幕样式
									</h2>
									<div className="space-y-2.5 text-sm">
										{[
											{ key: "burnIn", label: "烧录字幕到成片画面（关闭则走 1–3 秒无损直拷）" },
											{ key: "showSource", label: "显示原语言字幕（上层）" },
											{ key: "showTarget", label: "显示目标语言字幕（贴底）" },
											{ key: "frostedGlass", label: "毛玻璃胶囊底板（Liquid Glass）" },
										].map((item) => (
											<label
												key={item.key}
												className="flex items-center justify-between rounded-xl border border-white/10 bg-white/[0.03] px-4 py-3 cursor-pointer"
											>
												<span className="text-xs text-slate-200">{item.label}</span>
												<input
													type="checkbox"
													checked={Boolean(
														project.subtitleStyle[item.key as keyof typeof project.subtitleStyle],
													)}
													onChange={(e) =>
														void updateActiveProject((p) => ({
															...p,
															subtitleStyle: {
																...p.subtitleStyle,
																[item.key]: e.target.checked,
															},
														}))
													}
													className="h-4 w-4 accent-sky-400"
												/>
											</label>
										))}
									</div>
									<label className="block text-xs text-slate-400">
										字号: <span className="text-white tabular-nums">{project.subtitleStyle.fontSize}px</span>
										<input
											type="range"
											min={18}
											max={44}
											value={project.subtitleStyle.fontSize}
											onChange={(e) =>
												void updateActiveProject((p) => ({
													...p,
													subtitleStyle: {
														...p.subtitleStyle,
														fontSize: Number(e.target.value),
													},
												}))
											}
											className="mt-1 w-full accent-sky-400"
										/>
									</label>
								</div>

								{/* Live WYSIWYG Preview */}
								<div className="flex flex-col justify-center">
									<div className="relative aspect-video w-full overflow-hidden rounded-2xl border border-white/15 bg-slate-900">
										{project.video.thumbnailDataUrl && (
											<img
												src={project.video.thumbnailDataUrl}
												alt="preview"
												className="h-full w-full object-cover"
											/>
										)}
										<div className="absolute inset-x-4 bottom-4 flex flex-col items-center gap-1 text-center">
											<div
												className={`rounded-2xl px-4 py-2 transition ${
													project.subtitleStyle.frostedGlass ? "backdrop-blur-md border border-white/15" : ""
												}`}
												style={{ backgroundColor: project.subtitleStyle.backgroundColor }}
											>
												{project.subtitleStyle.showSource && (
													<div className="text-xs text-slate-200/90">
														视频画面永不上传服务器，浏览器全链路处理。
													</div>
												)}
												{project.subtitleStyle.showTarget && (
													<div
														className="font-medium leading-snug"
														style={{
															color: project.subtitleStyle.textColor,
															fontSize: `${Math.max(13, Math.round(project.subtitleStyle.fontSize * 0.62))}px`,
														}}
													>
														Your video never leaves the browser — instant AI dubbing.
													</div>
												)}
											</div>
										</div>
									</div>
								</div>
							</div>
						)}

						{/* Step 7: 9 Visual Filters + 3 Scopes + Press-and-hold Original Compare */}
						{step === 7 && (
							<div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
								<div className="space-y-4">
									<h2 className="text-lg font-semibold flex items-center gap-2">
										<Wand2 className="h-5 w-5 text-sky-400" /> Step 7 · 9 种画面风格与作用范围
									</h2>
									<div className="grid grid-cols-3 gap-2">
										{VIDEO_FILTERS.map((f) => {
											const selected = project.filter.style === f.id;
											return (
												<button
													key={f.id}
													type="button"
													onClick={() =>
														void updateActiveProject((p) => ({
															...p,
															filter: { ...p.filter, style: f.id },
														}))
													}
													className={`rounded-xl border px-3 py-2.5 text-xs font-medium transition ${
														selected
															? "border-sky-400 bg-sky-500/20 text-white"
															: "border-white/10 bg-white/[0.03] text-slate-300 hover:border-white/25"
													}`}
												>
													{f.name}
												</button>
											);
										})}
									</div>

									<div className="space-y-2">
										<div className="text-xs text-slate-400">滤镜作用范围</div>
										<div className="grid grid-cols-3 gap-2">
											{FILTER_SCOPES.map((sc) => (
												<button
													key={sc.id}
													type="button"
													onClick={() =>
														void updateActiveProject((p) => ({
															...p,
															filter: { ...p.filter, scope: sc.id },
														}))
													}
													className={`rounded-xl border p-2.5 text-left transition ${
														project.filter.scope === sc.id
															? "border-indigo-400 bg-indigo-500/20 text-white"
															: "border-white/10 bg-white/[0.03] text-slate-300"
													}`}
												>
													<div className="text-xs font-medium">{sc.label}</div>
													<div className="mt-0.5 text-[10px] text-slate-400">{sc.desc}</div>
												</button>
											))}
										</div>
									</div>
								</div>

								<div className="flex flex-col justify-center space-y-2">
									<div className="relative aspect-video w-full overflow-hidden rounded-2xl border border-white/15 bg-slate-900 select-none">
										{project.video.thumbnailDataUrl && (
											<img
												src={project.video.thumbnailDataUrl}
												alt="filter preview"
												className="h-full w-full object-cover transition-all duration-150"
												style={{
													filter: comparingOriginal ? "none" : activeFilter?.cssFilter ?? "none",
												}}
											/>
										)}
										<button
											type="button"
											onPointerDown={() => setComparingOriginal(true)}
											onPointerUp={() => setComparingOriginal(false)}
											onPointerLeave={() => setComparingOriginal(false)}
											className="absolute bottom-3 right-3 inline-flex items-center gap-1.5 rounded-full bg-black/65 px-3 py-1.5 text-xs text-white backdrop-blur hover:bg-black/80"
										>
											<Eye className="h-3.5 w-3.5" />
											{comparingOriginal ? "原画对比中" : t("holdCompare")}
										</button>
									</div>
								</div>
							</div>
						)}

						{/* Step 8: Review & Preflight Launch */}
						{step === 8 && (
							<div className="space-y-5">
								<h2 className="text-lg font-semibold flex items-center gap-2">
									<Rocket className="h-5 w-5 text-sky-400" /> Step 8 · 配置复核与浏览器能力预检
								</h2>
								<div className="grid grid-cols-1 gap-3 sm:grid-cols-3 text-xs">
									<div className="rounded-xl border border-white/10 bg-white/[0.03] p-4 space-y-1">
										<div className="text-slate-400">语言与翻译</div>
										<div className="font-medium text-white">
											{project.sourceLang.toUpperCase()} → {project.targetLangs.join(", ").toUpperCase()}
										</div>
										<div className="text-slate-400">
											模式: {project.translationMode.toUpperCase()} · 规整: {project.normalizeSource ? "开" : "关"}
										</div>
									</div>
									<div className="rounded-xl border border-white/10 bg-white/[0.03] p-4 space-y-1">
										<div className="text-slate-400">音频与音色</div>
										<div className="font-medium text-white">
											原声音量 {Math.round(project.audioMix.originalVolume * 100)}% · 环境音{" "}
											{project.audioMix.keepAmbientBGM ? "AI分离" : "关"}
										</div>
										<div className="text-slate-400">说话人配置: {String(project.speakerCountMode)}</div>
									</div>
									<div className="rounded-xl border border-white/10 bg-white/[0.03] p-4 space-y-1">
										<div className="text-slate-400">画面与导出通道</div>
										<div className="font-medium text-white">
											{project.subtitleStyle.burnIn || project.filter.style !== "none"
												? "WebCodecs 硬件加速渲染"
												: "Fast Mux 无损直拷 (1–3s)"}
										</div>
										<div className="text-slate-400">
											滤镜: {activeFilter?.name} ({project.filter.scope})
										</div>
									</div>
								</div>

								{/* Browser Capability Preflight */}
								<div className="grid grid-cols-2 gap-3 sm:grid-cols-4 text-xs">
									{[
										{ icon: Cpu, label: "WebCodecs 硬件编解码", ok: hasWebCodecs },
										{ icon: ShieldCheck, label: "COOP/COEP 跨源隔离", ok: hasSAB },
										{ icon: Sparkles, label: "WebGPU 人物分割", ok: hasWebGPU },
										{
											icon: HardDrive,
											label: `OPFS 3×空间 (${quota ? formatBytes(quota.availableBytes) : "OK"})`,
											ok: quota?.sufficient ?? true,
										},
									].map((cap) => (
										<div
											key={cap.label}
											className="flex items-center gap-2 rounded-xl border border-white/10 bg-white/[0.02] p-3"
										>
											<CheckCircle2
												className={`h-4 w-4 shrink-0 ${cap.ok ? "text-emerald-400" : "text-amber-400"}`}
											/>
											<span className="text-slate-200">{cap.label}</span>
										</div>
									))}
								</div>
							</div>
						)}
					</motion.div>
				</AnimatePresence>
			</LiquidGlassCard>

			{/* Bottom Navigation */}
			<div className="flex items-center justify-between">
				<button
					type="button"
					disabled={step === 1}
					onClick={() => goStep(step - 1)}
					className="inline-flex items-center gap-1.5 rounded-xl border border-white/10 bg-white/5 px-4 py-2 text-sm text-slate-300 hover:bg-white/10 disabled:opacity-40 transition"
				>
					<ArrowLeft className="h-4 w-4" /> {t("prevStep")}
				</button>
				{step < 8 ? (
					<button
						type="button"
						onClick={() => goStep(step + 1)}
						className="inline-flex items-center gap-1.5 rounded-xl bg-gradient-to-r from-sky-500 to-indigo-500 px-5 py-2 text-sm font-medium text-white shadow-lg shadow-sky-500/20 hover:brightness-110 transition"
					>
						{t("nextStep")} <ArrowRight className="h-4 w-4" />
					</button>
				) : (
					<button
						type="button"
						onClick={onLaunchPipeline}
						className="inline-flex items-center gap-2 rounded-xl bg-gradient-to-r from-emerald-500 to-sky-500 px-6 py-2.5 text-sm font-semibold text-white shadow-lg shadow-emerald-500/25 hover:brightness-110 transition"
					>
						<Rocket className="h-4 w-4" /> {t("startProcessing")}
					</button>
				)}
			</div>
		</div>
	);
}
