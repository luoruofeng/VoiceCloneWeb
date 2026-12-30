import createClient from "openapi-fetch";
import type { paths } from "./schema";

let cachedSessionToken: string | null = null;
let sessionPromise: Promise<string> | null = null;

export const apiClient = createClient<paths>({
	baseUrl: "",
	credentials: "include",
});

/**
 * Ensures the browser has a valid HMAC-signed anonymous session token
 * without hardcoding any static API key in frontend code.
 */
export async function ensureSession(): Promise<string> {
	if (cachedSessionToken) {
		return cachedSessionToken;
	}
	if (!sessionPromise) {
		sessionPromise = (async () => {
			const { data, error } = await apiClient.POST("/v1/session");
			if (error || !data?.token) {
				sessionPromise = null;
				throw new Error("Failed to establish browser session");
			}
			cachedSessionToken = data.token;
			return data.token;
		})();
	}
	return sessionPromise;
}

export async function authHeaders(): Promise<Record<string, string>> {
	const token = await ensureSession();
	return { "X-Session-Token": token };
}

export function getCachedSessionToken(): string | null {
	return cachedSessionToken;
}

export function clearSessionToken(): void {
	cachedSessionToken = null;
	sessionPromise = null;
}

/**
 * Sends a keepalive/beacon cancellation signal when the user aborts or closes the tab.
 */
export function notifyCancelJob(jobId: string): void {
	const token = cachedSessionToken;
	const headers: Record<string, string> = token ? { "X-Session-Token": token } : {};
	fetch(`/v1/jobs/${encodeURIComponent(jobId)}`, {
		method: "DELETE",
		headers,
		keepalive: true,
		credentials: "include",
	}).catch(() => {});
}
