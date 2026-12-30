import { Globe, Moon, Sparkles, Sun } from "lucide-react";
import { useEffect } from "react";
import "@/design-system/i18n";
import { setUILanguage, UI_LANGUAGES } from "@/design-system/i18n";
import { HomeWorkspace } from "./components/HomeWorkspace";
import { PreviewPlayer } from "./components/PreviewPlayer";
import { ProcessingView } from "./components/ProcessingView";
import { SetupWizard } from "./components/SetupWizard";
import { useStudioStore } from "./store/useStudioStore";

export function App() {
	const {
		theme,
		uiLang,
		view,
		projects,
		activeProjectId,
		errorMessage,
		setTheme,
		setUILang,
		setView,
		setError,
		loadProjects,
	} = useStudioStore();

	useEffect(() => {
		void loadProjects();
	}, [loadProjects]);

	const activeProject = projects.find((p) => p.id === activeProjectId) ?? null;

	return (
		<div
			className={`min-h-screen transition-colors duration-300 ${
				theme === "dark"
					? "bg-[radial-gradient(ellipse_at_top,_rgba(30,41,59,0.55),_#090b10_65%)] text-white"
					: "bg-[radial-gradient(ellipse_at_top,_rgba(186,230,253,0.45),_#f8fafc_70%)] text-slate-900"
			}`}
		>
			{/* Global Liquid Glass Navigation Bar */}
			<header className="sticky top-0 z-30 border-b border-white/10 bg-[#090b10]/70 backdrop-blur-xl">
				<div className="mx-auto flex max-w-6xl items-center justify-between px-6 py-3">
					<button
						type="button"
						onClick={() => setView("home")}
						className="flex items-center gap-2.5 text-sm font-semibold tracking-tight"
					>
						<span className="flex h-8 w-8 items-center justify-center rounded-xl bg-gradient-to-br from-sky-400 to-indigo-500 text-white shadow-md shadow-sky-500/25">
							<Sparkles className="h-4 w-4" />
						</span>
						<span>VoiceClone Studio</span>
					</button>

					<div className="flex items-center gap-2.5">
						<div className="inline-flex items-center gap-1.5 rounded-xl border border-white/10 bg-white/5 px-2.5 py-1 text-xs">
							<Globe className="h-3.5 w-3.5 text-sky-400" />
							<select
								aria-label="Interface Language"
								value={uiLang}
								onChange={(e) => {
									setUILang(e.target.value);
									setUILanguage(e.target.value);
								}}
								className="bg-transparent text-xs focus:outline-none"
							>
								{UI_LANGUAGES.map((l) => (
									<option key={l.code} value={l.code} className="bg-slate-900 text-white">
										{l.label}
									</option>
								))}
							</select>
						</div>

						<button
							type="button"
							aria-label="Toggle theme"
							onClick={() => setTheme(theme === "dark" ? "light" : "dark")}
							className="rounded-xl border border-white/10 bg-white/5 p-2 text-slate-300 hover:bg-white/10 transition"
						>
							{theme === "dark" ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
						</button>
					</div>
				</div>
			</header>

			{errorMessage && (
				<div className="mx-auto max-w-4xl px-6 pt-4">
					<div className="flex items-center justify-between rounded-xl border border-rose-500/40 bg-rose-500/10 px-4 py-2.5 text-xs text-rose-200">
						<span>{errorMessage}</span>
						<button type="button" onClick={() => setError(null)} className="underline">
							关闭
						</button>
					</div>
				</div>
			)}

			<main>
				{view === "home" || !activeProject ? (
					<HomeWorkspace />
				) : view === "wizard" ? (
					<SetupWizard
						project={activeProject}
						onLaunchPipeline={() => setView("processing")}
					/>
				) : view === "processing" ? (
					<ProcessingView
						project={activeProject}
						onCompleted={() => setView("preview")}
						onCancel={() => setView("wizard")}
					/>
				) : (
					<PreviewPlayer project={activeProject} />
				)}
			</main>
		</div>
	);
}
