import { motion } from "motion/react";
import { Film, HardDrive, Play, RotateCcw, Trash2, UploadCloud } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { checkStorageQuota, stageIndex, STAGE_ORDER, type StorageQuotaReport } from "@/core/storage";
import { LiquidGlassCard } from "@/design-system/LiquidGlassCard";
import { formatBytes, formatDuration, SPRING_PHYSICS } from "@/design-system/tokens";
import { useStudioStore } from "@/store/useStudioStore";

export function HomeWorkspace() {
	const { t } = useTranslation();
	const {
		projects,
		isImporting,
		importVideoFile,
		openProject,
		removeProject,
		clearAllCache,
	} = useStudioStore();
	const [dragging, setDragging] = useState(false);
	const [quota, setQuota] = useState<StorageQuotaReport | null>(null);
	const inputRef = useRef<HTMLInputElement | null>(null);

	useEffect(() => {
		void checkStorageQuota(0).then(setQuota);
	}, [projects.length]);

	const handleFiles = async (files: FileList | null) => {
		const file = files?.[0];
		if (!file) return;
		await importVideoFile(file);
	};

	return (
		<div className="mx-auto max-w-6xl space-y-8 px-6 py-8">
			{/* Top Storage Telemetry Bar */}
			<div className="flex flex-wrap items-center justify-between gap-4">
				<div>
					<h1 className="text-2xl font-semibold tracking-tight">{t("appTitle")}</h1>
					<p className="mt-1 text-sm text-slate-400">{t("appSubtitle")}</p>
				</div>
				<LiquidGlassCard className="px-4 py-2.5">
					<div className="flex items-center gap-4 text-xs">
						<div className="flex items-center gap-2 text-slate-300">
							<HardDrive className="h-4 w-4 text-sky-400" />
							<span>{t("localStorage")}:</span>
							<span className="font-medium tabular-nums text-white">
								{quota ? `${formatBytes(quota.usageBytes)} / ${formatBytes(quota.quotaBytes)}` : "计算中..."}
							</span>
						</div>
						{projects.length > 0 && (
							<button
								type="button"
								onClick={() => void clearAllCache()}
								className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-2.5 py-1 text-rose-300 hover:bg-rose-500/20 transition"
							>
								{t("clearCache")}
							</button>
						)}
					</div>
				</LiquidGlassCard>
			</div>

			{/* Magnetic Drag-and-Drop Zone */}
			<motion.div
				animate={dragging ? { scale: 1.012 } : { scale: 1 }}
				transition={SPRING_PHYSICS}
				onDragOver={(e) => {
					e.preventDefault();
					setDragging(true);
				}}
				onDragLeave={() => setDragging(false)}
				onDrop={(e) => {
					e.preventDefault();
					setDragging(false);
					void handleFiles(e.dataTransfer.files);
				}}
				onClick={() => inputRef.current?.click()}
				className={`liquid-glass group relative cursor-pointer overflow-hidden rounded-3xl border-2 border-dashed p-12 text-center transition ${
					dragging
						? "border-sky-400 bg-sky-500/10 shadow-[0_0_60px_-15px_rgba(56,189,248,0.5)]"
						: "border-white/15 hover:border-sky-400/50"
				}`}
			>
				<input
					ref={inputRef}
					type="file"
					accept="video/*,.mp4,.mov,.webm,.mkv"
					className="hidden"
					onChange={(e) => void handleFiles(e.target.files)}
				/>
				<div className="mx-auto flex h-16 w-16 items-center justify-center rounded-2xl bg-gradient-to-br from-sky-500/25 to-indigo-500/25 text-sky-300 ring-1 ring-white/15 group-hover:scale-105 transition">
					<UploadCloud className="h-8 w-8" />
				</div>
				<h2 className="mt-5 text-lg font-medium text-white">
					{isImporting ? "正在浏览器本地解复用音频与生成缩略图..." : t("dropTitle")}
				</h2>
				<p className="mt-2 text-sm text-slate-400">{t("dropDesc")}</p>
			</motion.div>

			{/* Local Projects Grid */}
			<section className="space-y-4">
				<div className="flex items-center justify-between">
					<h2 className="text-base font-medium text-slate-200">{t("projectsTitle")}</h2>
					<span className="text-xs text-slate-400 tabular-nums">{projects.length} 个工程</span>
				</div>

				{projects.length === 0 ? (
					<LiquidGlassCard className="p-10 text-center text-sm text-slate-400">
						{t("noProjects")}
					</LiquidGlassCard>
				) : (
					<div className="grid grid-cols-1 gap-5 md:grid-cols-2 lg:grid-cols-3">
						{projects.map((proj) => {
							const progressPct = Math.round(
								((stageIndex(proj.stage) + 1) / STAGE_ORDER.length) * 100,
							);
							const isReady = proj.stage === "mixed" || proj.stage === "exported";
							return (
								<LiquidGlassCard
									key={proj.id}
									interactive
									ambientColor={proj.video.ambientColor}
									className="flex flex-col overflow-hidden"
								>
									<div className="relative aspect-video w-full bg-slate-900/90 overflow-hidden">
										{proj.video.thumbnailDataUrl ? (
											<img
												src={proj.video.thumbnailDataUrl}
												alt={proj.title}
												className="h-full w-full object-cover"
											/>
										) : (
											<div className="flex h-full items-center justify-center text-slate-600">
												<Film className="h-10 w-10" />
											</div>
										)}
										<div className="absolute bottom-2 right-2 rounded-md bg-black/70 px-2 py-0.5 text-[11px] font-medium text-white backdrop-blur tabular-nums">
											{formatDuration(proj.video.durationMs)} · {proj.video.width}×{proj.video.height}
										</div>
									</div>

									<div className="flex flex-1 flex-col justify-between p-4 space-y-3">
										<div>
											<h3 className="truncate text-sm font-medium text-white">{proj.title}</h3>
											<div className="mt-2 flex flex-wrap gap-1.5">
												{proj.targetLangs.map((lang) => (
													<span
														key={lang}
														className="rounded-md bg-sky-500/15 px-2 py-0.5 text-[11px] font-medium text-sky-300 uppercase"
													>
														{lang}
													</span>
												))}
												<span className="rounded-md bg-white/10 px-2 py-0.5 text-[11px] text-slate-300">
													{proj.stage}
												</span>
											</div>
										</div>

										<div className="space-y-2">
											<div className="h-1.5 w-full overflow-hidden rounded-full bg-white/10">
												<div
													className="h-full rounded-full bg-gradient-to-r from-sky-400 to-emerald-400 transition-all"
													style={{ width: `${progressPct}%` }}
												/>
											</div>
											<div className="flex items-center justify-between gap-2 pt-1">
												<button
													type="button"
													onClick={() => void openProject(proj.id)}
													className="inline-flex flex-1 items-center justify-center gap-1.5 rounded-xl bg-sky-500/20 px-3 py-1.5 text-xs font-medium text-sky-200 hover:bg-sky-500/30 transition"
												>
													{isReady ? <Play className="h-3.5 w-3.5" /> : <RotateCcw className="h-3.5 w-3.5" />}
													{isReady ? t("openPreview") : t("resume")}
												</button>
												<button
													type="button"
													aria-label={t("deleteProject")}
													onClick={() => void removeProject(proj.id)}
													className="rounded-xl border border-white/10 p-1.5 text-slate-400 hover:border-rose-500/40 hover:text-rose-300 transition"
												>
													<Trash2 className="h-4 w-4" />
												</button>
											</div>
										</div>
									</div>
								</LiquidGlassCard>
							);
						})}
					</div>
				)}
			</section>
		</div>
	);
}
