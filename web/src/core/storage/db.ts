import Dexie, { type Table } from "dexie";

export type ProjectStage =
	| "imported"
	| "configured"
	| "transcribed"
	| "translated"
	| "voiced"
	| "aligned"
	| "mixed"
	| "exported";

export type TranslationMode = "fast" | "llm";
export type VoiceMode = "clone" | "preset";
export type VideoFilterStyle =
	| "none"
	| "softGlow"
	| "crystallize"
	| "pixelate"
	| "watercolor"
	| "gouache"
	| "japaneseFresh"
	| "neon"
	| "vintageFilm";
export type FilterScope = "fullFrame" | "personOnly" | "backgroundOnly";

export interface SubtitleCue {
	index: number;
	startMs: number;
	endMs: number;
	text: string;
	speakerId?: string; // "S1".."S4"
}

export interface SubtitleStyleConfig {
	burnIn: boolean;
	showSource: boolean;
	showTarget: boolean;
	fontSize: number; // 18..48
	textColor: string;
	backgroundColor: string;
	frostedGlass: boolean;
}

export interface AudioMixConfig {
	originalVolume: number; // 0..1
	keepAmbientBGM: boolean;
}

export interface FilterConfig {
	style: VideoFilterStyle;
	scope: FilterScope;
}

export interface ReferenceSelection {
	speakerId: string;
	startMs: number;
	endMs: number;
	transcript: string;
	snrDb?: number;
	uploadedVoiceId?: string;
}

export interface TargetLanguagePlan {
	lang: string;
	stage: ProjectStage;
	voiceMode: VoiceMode;
	voiceId?: string;
	presetVoiceId?: string;
	completedCues: number;
	totalCues: number;
	emptyTranslations: number;
	stretchedCues: number;
	trimmedCues: number;
	translatedCues: SubtitleCue[];
	usedVoiceClone: boolean;
	outputFileName?: string;
}

export interface VideoMetadata {
	fileName: string;
	fileSizeBytes: number;
	durationMs: number;
	width: number;
	height: number;
	fps: number;
	codec: string;
	ext: string;
	thumbnailDataUrl?: string;
	ambientColor?: string;
}

export interface ProjectManifest {
	id: string;
	title: string;
	createdAt: string;
	updatedAt: string;
	stage: ProjectStage;
	wizardStep: number; // 1..8
	video: VideoMetadata;

	// Step 1-3
	sourceLang: string; // "auto" or ISO 639-1
	detectedSourceLang?: string;
	translationMode: TranslationMode;
	normalizeSource: boolean;
	targetLangs: string[];

	// Step 4: Speaker & Reference
	speakerCountMode: "auto" | 1 | 2 | 3 | 4;
	references: ReferenceSelection[];

	// Step 5-7
	audioMix: AudioMixConfig;
	subtitleStyle: SubtitleStyleConfig;
	filter: FilterConfig;

	// Subtitles & Plans
	sourceCues: SubtitleCue[];
	plans: Record<string, TargetLanguagePlan>;
	lastError?: string;
}

export class VoiceCloneDB extends Dexie {
	projects!: Table<ProjectManifest, string>;

	constructor() {
		super("VoiceCloneStudioDB");
		this.version(1).stores({
			projects: "id, stage, updatedAt, createdAt",
		});
	}
}

export const db = new VoiceCloneDB();

export const STAGE_ORDER: ProjectStage[] = [
	"imported",
	"configured",
	"transcribed",
	"translated",
	"voiced",
	"aligned",
	"mixed",
	"exported",
];

export function stageIndex(stage: ProjectStage): number {
	return STAGE_ORDER.indexOf(stage);
}

export function createDefaultManifest(id: string, video: VideoMetadata): ProjectManifest {
	const now = new Date().toISOString();
	return {
		id,
		title: video.fileName.replace(/\.[^.]+$/, ""),
		createdAt: now,
		updatedAt: now,
		stage: "imported",
		wizardStep: 1,
		video,
		sourceLang: "auto",
		translationMode: "llm",
		normalizeSource: true,
		targetLangs: ["en"],
		speakerCountMode: 1,
		references: [],
		audioMix: {
			originalVolume: 0.12,
			keepAmbientBGM: false,
		},
		subtitleStyle: {
			burnIn: true,
			showSource: true,
			showTarget: true,
			fontSize: 28,
			textColor: "#ffffff",
			backgroundColor: "rgba(15, 23, 42, 0.58)",
			frostedGlass: true,
		},
		filter: {
			style: "none",
			scope: "fullFrame",
		},
		sourceCues: [],
		plans: {},
	};
}

export async function saveProject(manifest: ProjectManifest): Promise<void> {
	manifest.updatedAt = new Date().toISOString();
	await db.projects.put(manifest);
}

export async function updateProjectStage(
	projectId: string,
	stage: ProjectStage,
	patch?: Partial<ProjectManifest>,
): Promise<ProjectManifest | undefined> {
	const existing = await db.projects.get(projectId);
	if (!existing) return undefined;
	const updated: ProjectManifest = {
		...existing,
		...patch,
		stage,
		updatedAt: new Date().toISOString(),
	};
	await db.projects.put(updated);
	return updated;
}

export async function listProjects(): Promise<ProjectManifest[]> {
	return db.projects.orderBy("updatedAt").reverse().toArray();
}

export async function listResumableProjects(): Promise<ProjectManifest[]> {
	const all = await listProjects();
	return all.filter((p) => p.stage !== "exported");
}
