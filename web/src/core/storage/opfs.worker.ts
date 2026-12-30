/**
 * Dedicated Worker using FileSystemSyncAccessHandle for high-throughput
 * native-speed OPFS streaming I/O without blocking the UI thread.
 */

type WorkerRequest =
	| { id: number; op: "write"; path: string; data: ArrayBuffer }
	| { id: number; op: "read"; path: string }
	| { id: number; op: "exists"; path: string }
	| { id: number; op: "delete"; path: string }
	| { id: number; op: "deleteDir"; path: string };

async function resolveDir(segments: string[], create: boolean): Promise<FileSystemDirectoryHandle> {
	let dir = await navigator.storage.getDirectory();
	for (const seg of segments) {
		if (!seg) continue;
		dir = await dir.getDirectoryHandle(seg, { create });
	}
	return dir;
}

function splitPath(path: string): { dirs: string[]; name: string } {
	const clean = path.replace(/^\/+/, "").split("/").filter(Boolean);
	const name = clean.pop() ?? "";
	return { dirs: clean, name };
}

self.onmessage = async (event: MessageEvent<WorkerRequest>) => {
	const req = event.data;
	try {
		if (req.op === "write") {
			const { dirs, name } = splitPath(req.path);
			const dir = await resolveDir(dirs, true);
			const fileHandle = await dir.getFileHandle(name, { create: true });
			const handleWithSync = fileHandle as FileSystemFileHandle & {
				createSyncAccessHandle?: () => Promise<{
					truncate: (size: number) => void;
					write: (buf: ArrayBufferView | ArrayBuffer, opts?: { at?: number }) => number;
					flush: () => void;
					close: () => void;
				}>;
			};
			if (typeof handleWithSync.createSyncAccessHandle === "function") {
				const sync = await handleWithSync.createSyncAccessHandle();
				try {
					sync.truncate(0);
					sync.write(new Uint8Array(req.data), { at: 0 });
					sync.flush();
				} finally {
					sync.close();
				}
			} else {
				const writable = await fileHandle.createWritable();
				await writable.write(req.data);
				await writable.close();
			}
			self.postMessage({ id: req.id, ok: true });
			return;
		}

		if (req.op === "read") {
			const { dirs, name } = splitPath(req.path);
			const dir = await resolveDir(dirs, false);
			const fileHandle = await dir.getFileHandle(name, { create: false });
			const file = await fileHandle.getFile();
			const buf = await file.arrayBuffer();
			self.postMessage({ id: req.id, ok: true, data: buf }, { transfer: [buf] });
			return;
		}

		if (req.op === "exists") {
			const { dirs, name } = splitPath(req.path);
			try {
				const dir = await resolveDir(dirs, false);
				await dir.getFileHandle(name, { create: false });
				self.postMessage({ id: req.id, ok: true, data: true });
			} catch {
				self.postMessage({ id: req.id, ok: true, data: false });
			}
			return;
		}

		if (req.op === "delete" || req.op === "deleteDir") {
			const { dirs, name } = splitPath(req.path);
			try {
				const dir = await resolveDir(dirs, false);
				await dir.removeEntry(name, { recursive: req.op === "deleteDir" });
			} catch {
				// Ignore missing paths
			}
			self.postMessage({ id: req.id, ok: true });
		}
	} catch (err) {
		self.postMessage({
			id: req.id,
			ok: false,
			error: err instanceof Error ? err.message : String(err),
		});
	}
};
