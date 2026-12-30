import { CheckCircle2, Circle, Loader2, XCircle } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { PipelineOrchestrator, type PipelineProgress } from "@/core/pipeline/orchestrator";
import type { ProjectManifest, ProjectStage } from "@/core/storage";
import { LiquidGlassCard } from "@/design-system/LiquidGlassCard";
import { SmoothProgressRing } from "@/design-system/SmoothProgress";
import { useStudioStore } from "@/store/useStudioStore";

const TIMELINE_STAGES: Array<{ stage: ProjectStage; title: string; subtitle: string }> = [
	{ stage: "transcribed", title: "语音识别与词级断句", subtitle: "上传 16kHz 压缩音轨 → 识别后服务端立即焚毁" },
	{ stage: "translated", title: "源字幕规整与多语种翻译", subtitle: "上下文感知批量翻译（纯无状态 JSON）" },
	{ stage: "voiced", title: "原声克隆 / 预设配音合成", subtitle: "SSE 实时逐句流式回传 + OPFS 断点缓存" },
	{ stage: "aligned", title: "浏览器端变速不变调对齐", subtitle: "WSOLA 时长对齐 (≤2.0×) 与尾部静音裁切" },
	{ stage: "mixed", title: "48kHz 多轨混音与防爆音限幅", subtitle: "本地离线混音，完成后零等待实时预览" },
];

interface ProcessingViewProps {
	project: ProjectManifest;
	onCompleted: () => void;
	onCancel: () => void;
}

export function ProcessingView({ project, onCompleted, onCancel }: ProcessingViewProps) {
	const { activePcm48k, loadProjects } = useStudioStore();
	const [progress, setProgress] = useState<PipelineProgress>({
		stage: "transcribed",
		percent: 5,
		message: "准备启动全链路处理...",
	});
	const [error, setError] = useState<string | null>(null);
	const abortRef = useRef<AbortController | null>(null);
	const orchestratorRef = useRef<PipelineOrchestrator | null>(null);

	useEffect(() => {
		const controller = new AbortController();
		const orchestrator = new PipelineOrchestrator();
		abortRef.current = controller;
		orchestratorRef.current = orchestrator;

		const handleUnload = () => orchestrator.cancelAll();
		window.addEventListener("beforeunload", handleUnload);

		void (async () => {
			try {
				await orchestrator.run(project, activePcm48k, setProgress, controller.signal);
				await loadProjects();
				onCompleted();
			} catch (err) {
				if (!controller.signal.aborted) {
					setError(err instanceof Error ? err.message : "处理失败");
				}
			}
		})();

		return () => {
			window.removeEventListener("beforeunload", handleUnload);
			controller.abort();
		};
	}, [project.id]);

	const activeStageIdx = TIMELINE_STAGES.findIndex((s) => s.stage === progress.stage);

	return (
		<div className="mx-auto max-w-3xl px-6 py-10">
			<LiquidGlassCard ambientColor={project.video.ambientColor} className="p-8 space-y-8">
				<div className="flex flex-col items-center text-center space-y-4">
					<SmoothProgressRing
						progress={progress.percent}
						label={progress.activeLang ? progress.activeLang.toUpperCase() : "处理中"}
						etaText={progress.etaSeconds !== undefined ? `剩余 ~${progress.etaSeconds}s` : undefined}
					/>
					<div>
						<h2 className="text-xl font-semibold text-white">{project.title}</h2>
						<p className="mt-1 text-sm text-sky-300">{progress.message}</p>
					</div>
				</div>

				<div className="space-y-3">
					{TIMELINE_STAGES.map((item, idx) => {
						const done = idx < activeStageIdx || progress.percent >= 100;
						const running = idx === activeStageIdx && progress.percent < 100;
						return (
							<div
								key={item.stage}
								className={`flex items-center gap-3 rounded-xl border px-4 py-3 transition ${
									running
										? "border-sky-400/50 bg-sky-500/10"
										: done
											? "border-emerald-500/25 bg-emerald-500/5"
											: "border-white/5 bg-white/[0.02] opacity-60"
								}`}
							>
								{done ? (
									<CheckCircle2 className="h-5 w-5 text-emerald-400 shrink-0" />
								) : running ? (
									<Loader2 className="h-5 w-5 animate-spin text-sky-400 shrink-0" />
								) : (
									<Circle className="h-5 w-5 text-slate-600 shrink-0" />
								)}
								<div>
									<div className="text-sm font-medium text-white">{item.title}</div>
									<div className="text-xs text-slate-400">{item.subtitle}</div>
								</div>
							</div>
						);
					})}
				</div>

				{error && (
					<div className="flex items-center gap-2 rounded-xl border border-rose-500/40 bg-rose-500/10 p-4 text-sm text-rose-200">
						<XCircle className="h-5 w-5 shrink-0" />
						<span>{error}</span>
					</div>
				)}

				<div className="flex justify-center">
					<button
						type="button"
						onClick={() => {
							orchestratorRef.current?.cancelAll();
							abortRef.current?.abort();
							onCancel();
						}}
						className="rounded-xl border border-white/15 bg-white/5 px-5 py-2 text-sm text-slate-300 hover:bg-white/10 transition"
					>
						暂停并返回（已合成句自动保留在 OPFS 断点）
					</button>
				</div>
			</LiquidGlassCard>
		</div>
	);
}
