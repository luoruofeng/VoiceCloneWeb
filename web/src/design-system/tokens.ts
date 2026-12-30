import type { FilterScope, VideoFilterStyle } from "@/core/storage/db";

export const SPRING_PHYSICS = {
	type: "spring" as const,
	stiffness: 380,
	damping: 32,
	mass: 0.8,
};

export interface LanguageOption {
	code: string;
	label: string;
	nativeLabel: string;
	supportsClone: boolean;
}

export const SOURCE_LANGUAGES: LanguageOption[] = [
	{ code: "auto", label: "Auto Detect", nativeLabel: "自动探测", supportsClone: true },
	{ code: "zh", label: "Chinese", nativeLabel: "中文", supportsClone: true },
	{ code: "en", label: "English", nativeLabel: "English", supportsClone: true },
	{ code: "ja", label: "Japanese", nativeLabel: "日本語", supportsClone: true },
	{ code: "ko", label: "Korean", nativeLabel: "한국어", supportsClone: true },
	{ code: "es", label: "Spanish", nativeLabel: "Español", supportsClone: true },
	{ code: "fr", label: "French", nativeLabel: "Français", supportsClone: true },
	{ code: "de", label: "German", nativeLabel: "Deutsch", supportsClone: true },
	{ code: "pt", label: "Portuguese", nativeLabel: "Português", supportsClone: true },
	{ code: "ru", label: "Russian", nativeLabel: "Русский", supportsClone: true },
	{ code: "it", label: "Italian", nativeLabel: "Italiano", supportsClone: true },
	{ code: "ar", label: "Arabic", nativeLabel: "العربية", supportsClone: false },
	{ code: "hi", label: "Hindi", nativeLabel: "हिन्दी", supportsClone: false },
	{ code: "th", label: "Thai", nativeLabel: "ไทย", supportsClone: false },
	{ code: "vi", label: "Vietnamese", nativeLabel: "Tiếng Việt", supportsClone: false },
	{ code: "id", label: "Indonesian", nativeLabel: "Bahasa Indonesia", supportsClone: false },
	{ code: "tr", label: "Turkish", nativeLabel: "Türkçe", supportsClone: false },
	{ code: "nl", label: "Dutch", nativeLabel: "Nederlands", supportsClone: false },
	{ code: "pl", label: "Polish", nativeLabel: "Polski", supportsClone: false },
	{ code: "sv", label: "Swedish", nativeLabel: "Svenska", supportsClone: false },
];

export const TARGET_LANGUAGES = SOURCE_LANGUAGES.filter((l) => l.code !== "auto");

export interface FilterPreset {
	id: VideoFilterStyle;
	name: string;
	cssFilter: string;
	badgeColor: string;
}

export const VIDEO_FILTERS: FilterPreset[] = [
	{ id: "none", name: "原画", cssFilter: "none", badgeColor: "#64748b" },
	{ id: "softGlow", name: "柔光", cssFilter: "brightness(1.08) contrast(0.95) saturate(1.1) blur(0.4px)", badgeColor: "#f59e0b" },
	{ id: "crystallize", name: "晶格", cssFilter: "contrast(1.22) saturate(1.15)", badgeColor: "#38bdf8" },
	{ id: "pixelate", name: "像素", cssFilter: "contrast(1.18) saturate(1.25)", badgeColor: "#a855f7" },
	{ id: "watercolor", name: "水彩", cssFilter: "saturate(1.35) contrast(0.92) brightness(1.06)", badgeColor: "#06b6d4" },
	{ id: "gouache", name: "水粉", cssFilter: "saturate(1.42) contrast(1.12)", badgeColor: "#ec4899" },
	{ id: "japaneseFresh", name: "日系清透", cssFilter: "brightness(1.10) contrast(0.90) saturate(0.88) hue-rotate(-6deg)", badgeColor: "#34d399" },
	{ id: "neon", name: "霓虹", cssFilter: "contrast(1.32) saturate(1.75) hue-rotate(14deg)", badgeColor: "#d946ef" },
	{ id: "vintageFilm", name: "复古胶片", cssFilter: "sepia(0.32) contrast(1.08) brightness(0.96) saturate(0.85)", badgeColor: "#d97706" },
];

export const FILTER_SCOPES: Array<{ id: FilterScope; label: string; desc: string }> = [
	{ id: "fullFrame", label: "整帧画面", desc: "滤镜应用于完整视频画面" },
	{ id: "personOnly", label: "仅人物", desc: "WebGPU 人物分割，仅风格化前景人物" },
	{ id: "backgroundOnly", label: "仅背景", desc: "保留真实人物，仅风格化背景" },
];

export const WIZARD_STEPS = [
	{ step: 1, key: "source", title: "原语言" },
	{ step: 2, key: "translate", title: "翻译方式" },
	{ step: 3, key: "targets", title: "目标语言" },
	{ step: 4, key: "voice", title: "配音音色" },
	{ step: 5, key: "mix", title: "音频混合" },
	{ step: 6, key: "subtitles", title: "字幕样式" },
	{ step: 7, key: "filter", title: "画面风格" },
	{ step: 8, key: "review", title: "复核启动" },
] as const;

export function formatDuration(ms: number): string {
	const totalSec = Math.max(0, Math.floor(ms / 1000));
	const m = Math.floor(totalSec / 60);
	const s = totalSec % 60;
	return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

export function formatBytes(bytes: number): string {
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
	if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
	return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}
