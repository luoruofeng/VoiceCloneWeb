import i18n from "i18next";
import { initReactI18next } from "react-i18next";

export const UI_LANGUAGES = [
	{ code: "zh-CN", label: "简体中文", rtl: false },
	{ code: "zh-TW", label: "繁體中文", rtl: false },
	{ code: "en", label: "English", rtl: false },
	{ code: "ja", label: "日本語", rtl: false },
	{ code: "ko", label: "한국어", rtl: false },
	{ code: "es", label: "Español", rtl: false },
	{ code: "fr", label: "Français", rtl: false },
	{ code: "de", label: "Deutsch", rtl: false },
	{ code: "pt", label: "Português", rtl: false },
	{ code: "ru", label: "Русский", rtl: false },
	{ code: "it", label: "Italiano", rtl: false },
	{ code: "ar", label: "العربية", rtl: true },
	{ code: "hi", label: "हिन्दी", rtl: false },
] as const;

const zhCN = {
	appTitle: "VoiceClone Studio",
	appSubtitle: "视频画面永不上传 · 浏览器端全链路原声克隆配音",
	dropTitle: "拖入本地视频，或点击选择文件",
	dropDesc: "支持 MP4 / MOV / WebM / MKV · 全程在本地浏览器解复用，仅上传压缩音频",
	projectsTitle: "本地工程（IndexedDB + OPFS 断点续跑）",
	noProjects: "暂无本地工程，拖入一个视频开始创作",
	resume: "断点续跑",
	openPreview: "打开预览",
	deleteProject: "删除工程",
	clearCache: "一键清理缓存",
	localStorage: "本地存储空间",
	startProcessing: "开始处理",
	backHome: "返回大厅",
	nextStep: "下一步",
	prevStep: "上一步",
	exportVideo: "极速封装导出 MP4",
	downloadSrt: "导出双语 SRT",
	holdCompare: "长按对比原画",
	aiNotice: "本视频包含 AI 声音克隆配音，已写入合成标识元数据",
};

const en = {
	appTitle: "VoiceClone Studio",
	appSubtitle: "Zero Video Upload · Full Browser Voice Cloning & Video Dubbing",
	dropTitle: "Drop a local video here, or click to browse",
	dropDesc: "MP4 / MOV / WebM / MKV · Demuxed locally in browser, only compressed audio uploaded",
	projectsTitle: "Local Projects (IndexedDB + OPFS Checkpoint Resume)",
	noProjects: "No local projects yet. Drop a video above to begin.",
	resume: "Resume",
	openPreview: "Preview",
	deleteProject: "Delete",
	clearCache: "Clear Cache",
	localStorage: "OPFS Storage",
	startProcessing: "Start Pipeline",
	backHome: "Workspace",
	nextStep: "Next",
	prevStep: "Back",
	exportVideo: "Export MP4",
	downloadSrt: "Export SRT",
	holdCompare: "Hold to compare original",
	aiNotice: "AI voice cloning metadata embedded in exported MP4",
};

const ar = {
	...en,
	appSubtitle: "لا يتم رفع الفيديو أبداً · استنساخ الصوت والدبلجة محلياً في المتصفح",
	dropTitle: "اسحب ملف الفيديو هنا أو انقر للاختيار",
	projectsTitle: "المشاريع المحلية",
	startProcessing: "بدء المعالجة",
	nextStep: "التالي",
	prevStep: "السابق",
};

const resources: Record<string, { translation: Record<string, string> }> = {
	"zh-CN": { translation: zhCN },
	"zh-TW": { translation: { ...zhCN, appSubtitle: "影片畫面永不上傳 · 瀏覽器端全鏈路原聲克隆配音" } },
	en: { translation: en },
	ja: { translation: { ...en, appSubtitle: "動画はサーバー送信なし・ブラウザ完結ボイスクローン吹替", startProcessing: "処理を開始" } },
	ko: { translation: { ...en, appSubtitle: "영상 업로드 없음 · 브라우저 로컬 음성 복제 더빙", startProcessing: "처리 시작" } },
	es: { translation: { ...en, appSubtitle: "Sin subir video · Clonación de voz y doblaje en el navegador" } },
	fr: { translation: { ...en, appSubtitle: "Zéro envoi vidéo · Clonage vocal et doublage dans le navigateur" } },
	de: { translation: { ...en, appSubtitle: "Kein Video-Upload · Lokales Voice Cloning & Dubbing im Browser" } },
	pt: { translation: { ...en, appSubtitle: "Sem upload de vídeo · Clonagem de voz e dublagem no navegador" } },
	ru: { translation: { ...en, appSubtitle: "Без загрузки видео · Клонирование голоса и дубляж в браузере" } },
	it: { translation: { ...en, appSubtitle: "Nessun upload video · Clonazione vocale e doppiaggio nel browser" } },
	ar: { translation: ar },
	hi: { translation: { ...en, appSubtitle: "कोई वीडियो अपलोड नहीं · ब्राउज़र में वॉइस क्लोनिंग और डबिंग" } },
};

i18n.use(initReactI18next).init({
	resources,
	lng: "zh-CN",
	fallbackLng: "en",
	interpolation: { escapeValue: false },
});

export function setUILanguage(code: string): void {
	void i18n.changeLanguage(code);
	if (typeof document !== "undefined") {
		const meta = UI_LANGUAGES.find((l) => l.code === code);
		document.documentElement.dir = meta?.rtl ? "rtl" : "ltr";
		document.documentElement.lang = code;
	}
}

export default i18n;
