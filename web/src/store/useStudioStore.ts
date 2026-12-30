import { create } from "zustand";
import {
	createDefaultManifest,
	db,
	listProjects,
	opfs,
	ProjectPaths,
	type ProjectManifest,
	saveProject,
} from "@/core/storage";
import { extractAudioFromVideo } from "@/core/media/audioExtractor";
import { probeLocalVideo } from "@/core/media/probe";
import { pickReferenceSegments, type ReferenceCandidate } from "@/core/audio/referencePicker";

export type ActiveView = "home" | "wizard" | "processing" | "preview";

interface StudioState {
	theme: "dark" | "light";
	uiLang: string;
	view: ActiveView;
	projects: ProjectManifest[];
	activeProjectId: string | null;
	activePcm48k: Float32Array | null;
	referenceCandidates: ReferenceCandidate[];
	isImporting: boolean;
	errorMessage: string | null;

	setTheme: (theme: "dark" | "light") => void;
	setUILang: (lang: string) => void;
	setView: (view: ActiveView) => void;
	loadProjects: () => Promise<void>;
	importVideoFile: (file: File) => Promise<ProjectManifest>;
	openProject: (projectId: string, view?: ActiveView) => Promise<void>;
	updateActiveProject: (updater: (p: ProjectManifest) => ProjectManifest) => Promise<void>;
	removeProject: (projectId: string) => Promise<void>;
	clearAllCache: () => Promise<void>;
	setError: (msg: string | null) => void;
}

export const useStudioStore = create<StudioState>((set, get) => ({
	theme: "dark",
	uiLang: "zh-CN",
	view: "home",
	projects: [],
	activeProjectId: null,
	activePcm48k: null,
	referenceCandidates: [],
	isImporting: false,
	errorMessage: null,

	setTheme: (theme) => {
		if (typeof document !== "undefined") {
			document.documentElement.classList.toggle("dark", theme === "dark");
			document.documentElement.classList.toggle("light", theme === "light");
		}
		set({ theme });
	},

	setUILang: (uiLang) => set({ uiLang }),
	setView: (view) => set({ view }),
	setError: (errorMessage) => set({ errorMessage }),

	loadProjects: async () => {
		const projects = await listProjects();
		set({ projects });
	},

	importVideoFile: async (file) => {
		set({ isImporting: true, errorMessage: null });
		try {
			const id = `proj_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 7)}`;
			const meta = await probeLocalVideo(file);
			const manifest = createDefaultManifest(id, meta);

			// Stream video into OPFS (never uploaded to server)
			await opfs.writeBlob(ProjectPaths.sourceVideo(id, meta.ext), file);

			// Extract 48kHz local audio + 16kHz upload audio in browser
			const extracted = await extractAudioFromVideo(file);
			await opfs.writeBlob(ProjectPaths.sourceAudio(id), extracted.wav48kBlob);
			await opfs.writeBlob(ProjectPaths.uploadAudio(id), extracted.upload16kBlob);

			// Auto-pick Top-3 cleanest 3-10s reference speech segments via VAD/SNR
			const candidates = pickReferenceSegments(extracted.pcm48k, extracted.sampleRate48k, {
				targetDurationMs: 6000,
				topK: 3,
			});
			if (candidates[0]) {
				manifest.references = [
					{
						speakerId: "S1",
						startMs: candidates[0].startMs,
						endMs: candidates[0].endMs,
						transcript: "",
						snrDb: candidates[0].snrDb,
					},
				];
			}

			await saveProject(manifest);
			const projects = await listProjects();
			set({
				projects,
				activeProjectId: id,
				activePcm48k: extracted.pcm48k,
				referenceCandidates: candidates,
				view: "wizard",
				isImporting: false,
			});
			return manifest;
		} catch (err) {
			set({
				isImporting: false,
				errorMessage: err instanceof Error ? err.message : "Failed to import video",
			});
			throw err;
		}
	},

	openProject: async (projectId, targetView) => {
		const proj = await db.projects.get(projectId);
		if (!proj) return;
		let pcm: Float32Array | null = null;
		let candidates: ReferenceCandidate[] = [];
		try {
			const audioPath = ProjectPaths.sourceAudio(projectId);
			if (await opfs.exists(audioPath)) {
				const buf = await opfs.readArrayBuffer(audioPath);
				// Parse 16-bit PCM WAV payload (skip 44-byte header)
				if (buf.byteLength > 44) {
					const view = new Int16Array(buf, 44);
					pcm = new Float32Array(view.length);
					for (let i = 0; i < view.length; i++) {
						pcm[i] = (view[i] ?? 0) / 32768;
					}
					candidates = pickReferenceSegments(pcm, 48000, { targetDurationMs: 6000, topK: 3 });
				}
			}
		} catch {
			// Ignore if local audio not yet extracted
		}

		const nextView: ActiveView =
			targetView ??
			(proj.stage === "mixed" || proj.stage === "exported"
				? "preview"
				: proj.stage === "imported" || proj.stage === "configured"
					? "wizard"
					: "processing");

		set({
			activeProjectId: projectId,
			activePcm48k: pcm,
			referenceCandidates: candidates,
			view: nextView,
		});
	},

	updateActiveProject: async (updater) => {
		const { activeProjectId, projects } = get();
		if (!activeProjectId) return;
		const current = projects.find((p) => p.id === activeProjectId) ?? (await db.projects.get(activeProjectId));
		if (!current) return;
		const updated = updater(current);
		await saveProject(updated);
		const fresh = await listProjects();
		set({ projects: fresh });
	},

	removeProject: async (projectId) => {
		await opfs.deleteProject(projectId);
		await db.projects.delete(projectId);
		const projects = await listProjects();
		const activeProjectId = get().activeProjectId === projectId ? null : get().activeProjectId;
		set({
			projects,
			activeProjectId,
			view: activeProjectId ? get().view : "home",
		});
	},

	clearAllCache: async () => {
		await opfs.clearAll();
		await db.projects.clear();
		set({ projects: [], activeProjectId: null, activePcm48k: null, view: "home" });
	},
}));
