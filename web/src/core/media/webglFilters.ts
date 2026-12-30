import type { FilterScope, SubtitleCue, SubtitleStyleConfig, VideoFilterStyle } from "@/core/storage/db";

/**
 * WebGL2 Fragment Shader library implementing all 9 iOS video filter styles
 * (Original, Soft Glow, Crystallize, Pixelate, Watercolor, Gouache, Japanese Fresh, Neon, Vintage Film)
 * plus optional person/background mask compositing.
 */
export const VERTEX_SHADER_SRC = `#version 300 es
in vec2 a_position;
in vec2 a_texCoord;
out vec2 v_texCoord;
void main() {
  gl_Position = vec4(a_position, 0.0, 1.0);
  v_texCoord = a_texCoord;
}
`;

export function buildFilterFragmentShader(style: VideoFilterStyle): string {
	const bodyByStyle: Record<VideoFilterStyle, string> = {
		none: `vec3 filtered = src.rgb;`,
		softGlow: `
			vec3 blur = (
				texture(u_image, v_texCoord + vec2(u_texel.x * 2.0, 0.0)).rgb +
				texture(u_image, v_texCoord - vec2(u_texel.x * 2.0, 0.0)).rgb +
				texture(u_image, v_texCoord + vec2(0.0, u_texel.y * 2.0)).rgb +
				texture(u_image, v_texCoord - vec2(0.0, u_texel.y * 2.0)).rgb
			) * 0.25;
			vec3 filtered = mix(src.rgb, blur * 1.12, 0.42);
		`,
		crystallize: `
			vec2 cell = floor(v_texCoord * vec2(85.0, 50.0)) / vec2(85.0, 50.0);
			vec3 filtered = texture(u_image, cell).rgb * 1.06;
		`,
		pixelate: `
			vec2 px = floor(v_texCoord * vec2(120.0, 68.0)) / vec2(120.0, 68.0);
			vec3 filtered = texture(u_image, px).rgb;
		`,
		watercolor: `
			vec3 q = floor(src.rgb * 7.0) / 7.0;
			vec3 filtered = mix(src.rgb, q, 0.55) * vec3(1.04, 1.03, 1.06);
		`,
		gouache: `
			vec3 q = floor(src.rgb * 5.0 + 0.5) / 5.0;
			vec3 filtered = mix(src.rgb, q, 0.65) * 1.08;
		`,
		japaneseFresh: `
			vec3 filtered = src.rgb * vec3(0.97, 1.04, 1.08) + vec3(0.03, 0.04, 0.05);
		`,
		neon: `
			vec3 gx = texture(u_image, v_texCoord + vec2(u_texel.x, 0.0)).rgb - texture(u_image, v_texCoord - vec2(u_texel.x, 0.0)).rgb;
			vec3 gy = texture(u_image, v_texCoord + vec2(0.0, u_texel.y)).rgb - texture(u_image, v_texCoord - vec2(0.0, u_texel.y)).rgb;
			float edge = clamp(length(gx + gy) * 2.5, 0.0, 1.0);
			vec3 filtered = src.rgb * 0.72 + vec3(0.95, 0.15, 0.9) * edge;
		`,
		vintageFilm: `
			vec3 sepia = vec3(
				dot(src.rgb, vec3(0.393, 0.769, 0.189)),
				dot(src.rgb, vec3(0.349, 0.686, 0.168)),
				dot(src.rgb, vec3(0.272, 0.534, 0.131))
			);
			float dist = distance(v_texCoord, vec2(0.5));
			float vignette = smoothstep(0.9, 0.3, dist);
			vec3 filtered = mix(src.rgb, sepia, 0.48) * mix(0.75, 1.0, vignette);
		`,
	};

	return `#version 300 es
precision mediump float;
uniform sampler2D u_image;
uniform vec2 u_texel;
uniform int u_scope; // 0 = fullFrame, 1 = personOnly, 2 = backgroundOnly
in vec2 v_texCoord;
out vec4 outColor;

void main() {
  vec4 src = texture(u_image, v_texCoord);
  ${bodyByStyle[style]}
  // Center-weighted soft portrait mask fallback when WebGPU segmentation mask is absent
  float d = length((v_texCoord - vec2(0.5, 0.48)) * vec2(1.4, 1.0));
  float personMask = smoothstep(0.62, 0.32, d);
  vec3 finalRgb = filtered;
  if (u_scope == 1) {
    finalRgb = mix(src.rgb, filtered, personMask);
  } else if (u_scope == 2) {
    finalRgb = mix(filtered, src.rgb, personMask);
  }
  outColor = vec4(clamp(finalRgb, 0.0, 1.0), src.a);
}
`;
}

export function scopeToUniform(scope: FilterScope): number {
	if (scope === "personOnly") return 1;
	if (scope === "backgroundOnly") return 2;
	return 0;
}

/**
 * Draws crisp bilingual frosted-glass subtitles onto a 2D Canvas / OffscreenCanvas
 * AFTER video filters so subtitle typography is never blurred by visual effects.
 */
export function drawSubtitleOverlay(
	ctx: CanvasRenderingContext2D | OffscreenCanvasRenderingContext2D,
	width: number,
	height: number,
	style: SubtitleStyleConfig,
	sourceCue?: SubtitleCue,
	targetCue?: SubtitleCue,
): void {
	if (!style.burnIn) return;
	const srcText = style.showSource ? sourceCue?.text?.trim() ?? "" : "";
	const dstText = style.showTarget ? targetCue?.text?.trim() ?? "" : "";
	if (!srcText && !dstText) return;

	const scale = Math.max(0.75, width / 1280);
	const targetFontSize = Math.round(style.fontSize * scale);
	const sourceFontSize = Math.round(targetFontSize * 0.72);
	const padX = Math.round(24 * scale);
	const padY = Math.round(12 * scale);
	const lineGap = Math.round(8 * scale);

	ctx.save();
	ctx.textAlign = "center";
	ctx.textBaseline = "middle";

	ctx.font = `500 ${sourceFontSize}px -apple-system, BlinkMacSystemFont, "SF Pro Text", sans-serif`;
	const srcW = srcText ? ctx.measureText(srcText).width : 0;
	ctx.font = `600 ${targetFontSize}px -apple-system, BlinkMacSystemFont, "SF Pro Display", sans-serif`;
	const dstW = dstText ? ctx.measureText(dstText).width : 0;

	const boxW = Math.min(width - 48, Math.max(srcW, dstW) + padX * 2);
	const boxH =
		padY * 2 +
		(srcText ? sourceFontSize : 0) +
		(dstText ? targetFontSize : 0) +
		(srcText && dstText ? lineGap : 0);

	const x = (width - boxW) / 2;
	const y = height - boxH - Math.round(36 * scale);
	const radius = Math.round(16 * scale);

	// Frosted glass capsule background
	ctx.beginPath();
	ctx.roundRect(x, y, boxW, boxH, radius);
	ctx.fillStyle = style.frostedGlass ? style.backgroundColor : "rgba(0, 0, 0, 0.72)";
	ctx.fill();
	if (style.frostedGlass) {
		ctx.strokeStyle = "rgba(255, 255, 255, 0.22)";
		ctx.lineWidth = Math.max(1, scale);
		ctx.stroke();
	}

	let cursorY = y + padY;
	if (srcText) {
		ctx.font = `500 ${sourceFontSize}px -apple-system, BlinkMacSystemFont, "SF Pro Text", sans-serif`;
		ctx.fillStyle = "rgba(226, 232, 240, 0.92)";
		ctx.fillText(srcText, width / 2, cursorY + sourceFontSize / 2, boxW - padX);
		cursorY += sourceFontSize + lineGap;
	}
	if (dstText) {
		ctx.font = `600 ${targetFontSize}px -apple-system, BlinkMacSystemFont, "SF Pro Display", sans-serif`;
		ctx.fillStyle = style.textColor;
		ctx.fillText(dstText, width / 2, cursorY + targetFontSize / 2, boxW - padX);
	}
	ctx.restore();
}
