import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const isolationHeaders = {
	"Cross-Origin-Opener-Policy": "same-origin",
	"Cross-Origin-Embedder-Policy": "require-corp",
};

export default defineConfig({
	plugins: [react(), tailwindcss()],
	resolve: {
		alias: {
			"@": path.resolve(__dirname, "./src"),
		},
	},
	server: {
		port: 5173,
		headers: isolationHeaders,
		proxy: {
			"/v1": {
				target: process.env.VITE_API_ORIGIN ?? "http://localhost:8080",
				changeOrigin: true,
			},
			"/health": {
				target: process.env.VITE_API_ORIGIN ?? "http://localhost:8080",
				changeOrigin: true,
			},
		},
	},
	preview: {
		headers: isolationHeaders,
	},
	worker: {
		format: "es",
	},
});
