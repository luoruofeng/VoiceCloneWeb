/**
 * Origin Private File System (OPFS) large-file storage manager mirroring iOS ProjectPaths:
 *   projects/<projectId>/
 *     ├─ source/original.<ext>
 *     ├─ audio/source_48k.wav
 *     ├─ audio/upload_16k.opus
 *     ├─ audio/ambient.opus
 *     ├─ tts/<lang>/0001.opus
 *     ├─ aligned/<lang>/0001.wav
 *     ├─ mixed/<lang>.wav
 *     └─ output/<name>-<lang>.mp4
 *
 * Uses a Dedicated Worker with FileSystemSyncAccessHandle in browsers that support it,
 * and falls back transparently to an in-memory map in test/jsdom environments.
 */

export interface StorageQuotaReport {
	usageBytes: number;
	quotaBytes: number;
	availableBytes: number;
	requiredBytes: number;
	sufficient: boolean;
}

export const ProjectPaths = {
	root: (projectId: string) => `projects/${projectId}`,
	sourceVideo: (projectId: string, ext = "mp4") => `projects/${projectId}/source/original.${ext}`,
	sourceAudio: (projectId: string) => `projects/${projectId}/audio/source_48k.wav`,
	uploadAudio: (projectId: string) => `projects/${projectId}/audio/upload_16k.opus`,
	ambientAudio: (projectId: string) => `projects/${projectId}/audio/ambient.opus`,
	ttsCue: (projectId: string, lang: string, index: number, ext = "opus") =>
		`projects/${projectId}/tts/${lang}/${String(index).padStart(4, "0")}.${ext}`,
	alignedCue: (projectId: string, lang: string, index: number) =>
		`projects/${projectId}/aligned/${lang}/${String(index).padStart(4, "0")}.wav`,
	mixedTrack: (projectId: string, lang: string) => `projects/${projectId}/mixed/${lang}.wav`,
	outputVideo: (projectId: string, baseName: string, lang: string) =>
		`projects/${projectId}/output/${baseName}-${lang}.mp4`,
};

class OPFSStorage {
	private memoryFallback = new Map<string, Uint8Array>();
	private worker: Worker | null = null;
	private nextId = 1;
	private pending = new Map<
		number,
		{ resolve: (value: unknown) => void; reject: (err: Error) => void }
	>();

	private get hasOPFS(): boolean {
		return (
			typeof navigator !== "undefined" &&
			typeof navigator.storage !== "undefined" &&
			typeof navigator.storage.getDirectory === "function"
		);
	}

	private getWorker(): Worker | null {
		if (!this.hasOPFS || typeof Worker === "undefined") {
			return null;
		}
		if (!this.worker) {
			try {
				this.worker = new Worker(new URL("./opfs.worker.ts", import.meta.url), {
					type: "module",
				});
				this.worker.onmessage = (event: MessageEvent<{ id: number; ok: boolean; data?: unknown; error?: string }>) => {
					const { id, ok, data, error } = event.data;
					const slot = this.pending.get(id);
					if (!slot) return;
					this.pending.delete(id);
					if (ok) {
						slot.resolve(data);
					} else {
						slot.reject(new Error(error ?? "OPFS worker error"));
					}
				};
			} catch {
				return null;
			}
		}
		return this.worker;
	}

	private callWorker<T>(
		payload: Record<string, unknown>,
		transfer: Transferable[] = [],
	): Promise<T> {
		const worker = this.getWorker();
		if (!worker) {
			return Promise.reject(new Error("OPFS worker unavailable"));
		}
		const id = this.nextId++;
		return new Promise<T>((resolve, reject) => {
			this.pending.set(id, {
				resolve: resolve as (v: unknown) => void,
				reject,
			});
			worker.postMessage({ id, ...payload }, transfer);
		});
	}

	async writeBlob(path: string, blob: Blob | ArrayBuffer | Uint8Array): Promise<void> {
		const buf =
			blob instanceof ArrayBuffer
				? blob.slice(0)
				: blob instanceof Uint8Array
					? blob.slice().buffer
					: await blob.arrayBuffer();

		if (!this.hasOPFS) {
			this.memoryFallback.set(path, new Uint8Array(buf));
			return;
		}
		const worker = this.getWorker();
		if (worker) {
			await this.callWorker({ op: "write", path, data: buf }, [buf]);
			return;
		}
		// Direct OPFS main-thread fallback
		const segments = path.replace(/^\/+/, "").split("/").filter(Boolean);
		const fileName = segments.pop();
		if (!fileName) return;
		let dir = await navigator.storage.getDirectory();
		for (const seg of segments) {
			dir = await dir.getDirectoryHandle(seg, { create: true });
		}
		const handle = await dir.getFileHandle(fileName, { create: true });
		const writable = await handle.createWritable();
		await writable.write(buf);
		await writable.close();
	}

	async readArrayBuffer(path: string): Promise<ArrayBuffer> {
		if (!this.hasOPFS) {
			const hit = this.memoryFallback.get(path);
			if (!hit) throw new Error(`File not found in storage: ${path}`);
			return hit.slice().buffer;
		}
		const worker = this.getWorker();
		if (worker) {
			return this.callWorker<ArrayBuffer>({ op: "read", path });
		}
		const segments = path.replace(/^\/+/, "").split("/").filter(Boolean);
		const fileName = segments.pop();
		if (!fileName) throw new Error(`Invalid path: ${path}`);
		let dir = await navigator.storage.getDirectory();
		for (const seg of segments) {
			dir = await dir.getDirectoryHandle(seg, { create: false });
		}
		const handle = await dir.getFileHandle(fileName, { create: false });
		const file = await handle.getFile();
		return file.arrayBuffer();
	}

	async readBlob(path: string, mimeType = "application/octet-stream"): Promise<Blob> {
		const buf = await this.readArrayBuffer(path);
		return new Blob([buf], { type: mimeType });
	}

	async exists(path: string): Promise<boolean> {
		if (!this.hasOPFS) {
			return this.memoryFallback.has(path);
		}
		const worker = this.getWorker();
		if (worker) {
			return this.callWorker<boolean>({ op: "exists", path });
		}
		try {
			const segments = path.replace(/^\/+/, "").split("/").filter(Boolean);
			const fileName = segments.pop();
			if (!fileName) return false;
			let dir = await navigator.storage.getDirectory();
			for (const seg of segments) {
				dir = await dir.getDirectoryHandle(seg, { create: false });
			}
			await dir.getFileHandle(fileName, { create: false });
			return true;
		} catch {
			return false;
		}
	}

	async deleteFile(path: string): Promise<void> {
		if (!this.hasOPFS) {
			this.memoryFallback.delete(path);
			return;
		}
		const worker = this.getWorker();
		if (worker) {
			await this.callWorker({ op: "delete", path });
			return;
		}
		try {
			const segments = path.replace(/^\/+/, "").split("/").filter(Boolean);
			const fileName = segments.pop();
			if (!fileName) return;
			let dir = await navigator.storage.getDirectory();
			for (const seg of segments) {
				dir = await dir.getDirectoryHandle(seg, { create: false });
			}
			await dir.removeEntry(fileName);
		} catch {
			// Ignore missing
		}
	}

	async deleteProject(projectId: string): Promise<void> {
		const prefix = ProjectPaths.root(projectId);
		if (!this.hasOPFS) {
			for (const key of Array.from(this.memoryFallback.keys())) {
				if (key === prefix || key.startsWith(`${prefix}/`)) {
					this.memoryFallback.delete(key);
				}
			}
			return;
		}
		const worker = this.getWorker();
		if (worker) {
			await this.callWorker({ op: "deleteDir", path: prefix });
			return;
		}
		try {
			const root = await navigator.storage.getDirectory();
			const projectsDir = await root.getDirectoryHandle("projects", { create: false });
			await projectsDir.removeEntry(projectId, { recursive: true });
		} catch {
			// Ignore missing
		}
	}

	async clearAll(): Promise<void> {
		if (!this.hasOPFS) {
			this.memoryFallback.clear();
			return;
		}
		const worker = this.getWorker();
		if (worker) {
			await this.callWorker({ op: "deleteDir", path: "projects" });
			return;
		}
		try {
			const root = await navigator.storage.getDirectory();
			await root.removeEntry("projects", { recursive: true });
		} catch {
			// Ignore missing
		}
	}
}

export const opfs = new OPFSStorage();

/**
 * Checks browser storage quota against 3x video size (matching iOS pre-flight space check).
 */
export async function checkStorageQuota(videoBytes: number): Promise<StorageQuotaReport> {
	const requiredBytes = Math.max(videoBytes * 3, 50 * 1024 * 1024);
	if (typeof navigator === "undefined" || !navigator.storage?.estimate) {
		return {
			usageBytes: 0,
			quotaBytes: 4 * 1024 * 1024 * 1024,
			availableBytes: 4 * 1024 * 1024 * 1024,
			requiredBytes,
			sufficient: true,
		};
	}
	const est = await navigator.storage.estimate();
	const usageBytes = est.usage ?? 0;
	const quotaBytes = est.quota ?? 2 * 1024 * 1024 * 1024;
	const availableBytes = Math.max(0, quotaBytes - usageBytes);
	return {
		usageBytes,
		quotaBytes,
		availableBytes,
		requiredBytes,
		sufficient: availableBytes >= requiredBytes,
	};
}
