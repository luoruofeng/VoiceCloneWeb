import type { VideoMetadata } from "@/core/storage/db";

/**
 * Probes a local video File directly in the browser without uploading a single byte.
 * Extracts resolution, duration, WebP cover thumbnail, and dominant ambient glow color.
 */
export async function probeLocalVideo(file: File): Promise<VideoMetadata> {
	const ext = file.name.split(".").pop()?.toLowerCase() ?? "mp4";
	const fallback: VideoMetadata = {
		fileName: file.name,
		fileSizeBytes: file.size,
		durationMs: 10_000,
		width: 1920,
		height: 1080,
		fps: 30,
		codec: ext === "webm" ? "vp9" : "avc1",
		ext,
		ambientColor: "rgba(56, 189, 248, 0.22)",
	};

	if (typeof document === "undefined" || typeof URL === "undefined") {
		return fallback;
	}

	const url = URL.createObjectURL(file);
	try {
		const video = document.createElement("video");
		video.preload = "metadata";
		video.muted = true;
		video.playsInline = true;
		video.src = url;

		await new Promise<void>((resolve, reject) => {
			const timer = window.setTimeout(() => reject(new Error("Video metadata timeout")), 8000);
			video.onloadeddata = () => {
				window.clearTimeout(timer);
				resolve();
			};
			video.onerror = () => {
				window.clearTimeout(timer);
				reject(new Error("Failed to decode video metadata"));
			};
		});

		const durationMs = Number.isFinite(video.duration)
			? Math.max(1000, Math.round(video.duration * 1000))
			: fallback.durationMs;
		const width = video.videoWidth || fallback.width;
		const height = video.videoHeight || fallback.height;

		// Seek slightly into the video for a crisp cover thumbnail
		const seekTarget = Math.min(1.0, (durationMs / 1000) * 0.15);
		if (seekTarget > 0.05) {
			await new Promise<void>((resolve) => {
				const timer = window.setTimeout(resolve, 1500);
				video.onseeked = () => {
					window.clearTimeout(timer);
					resolve();
				};
				video.currentTime = seekTarget;
			});
		}

		const { thumbnailDataUrl, ambientColor } = captureThumbnailAndAmbientColor(video);
		return {
			fileName: file.name,
			fileSizeBytes: file.size,
			durationMs,
			width,
			height,
			fps: 30,
			codec: ext === "webm" ? "vp9" : "avc1",
			ext,
			thumbnailDataUrl,
			ambientColor,
		};
	} catch {
		return fallback;
	} finally {
		URL.revokeObjectURL(url);
	}
}

function captureThumbnailAndAmbientColor(video: HTMLVideoElement): {
	thumbnailDataUrl?: string;
	ambientColor: string;
} {
	try {
		const canvas = document.createElement("canvas");
		const targetW = 480;
		const ratio = video.videoHeight && video.videoWidth ? video.videoHeight / video.videoWidth : 9 / 16;
		canvas.width = targetW;
		canvas.height = Math.max(120, Math.round(targetW * ratio));
		const ctx = canvas.getContext("2d");
		if (!ctx) return { ambientColor: "rgba(56, 189, 248, 0.22)" };
		ctx.drawImage(video, 0, 0, canvas.width, canvas.height);

		const img = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
		let r = 0;
		let g = 0;
		let b = 0;
		let count = 0;
		for (let i = 0; i < img.length; i += 64) {
			r += img[i] ?? 0;
			g += img[i + 1] ?? 0;
			b += img[i + 2] ?? 0;
			count++;
		}
		const avgR = count ? Math.round(r / count) : 56;
		const avgG = count ? Math.round(g / count) : 189;
		const avgB = count ? Math.round(b / count) : 248;

		return {
			thumbnailDataUrl: canvas.toDataURL("image/webp", 0.82),
			ambientColor: `rgba(${avgR}, ${avgG}, ${avgB}, 0.26)`,
		};
	} catch {
		return { ambientColor: "rgba(56, 189, 248, 0.22)" };
	}
}
